package modkit

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

const (
	envOK      = `{"ok":true,"result":{"data":"AA=="}}`
	envFailure = `{"ok":false,"error":{"code":"launch_failed","message":"private-marker"}}`
	envMissing = `{"ok":false,"error":{"code":"agent_not_found","message":"private-marker"}}`
)

func TestRuntimeEnvironmentUnix(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	token, err := reg.Mint(plugins.Identity{Name: "worker", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermRuntimeEnvironment}})
	if err != nil {
		t.Fatal(err)
	}
	const dir = "/work/\xff"
	want := []string{"EMPTY=", "A=one=two\nthree", "\xff=\xfe", "A=last"}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Environment: func(ctx context.Context, name string) (string, []string, error) {
		switch name {
		case "":
			return "", want, nil
		case "alice":
			return dir, want, nil
		case "missing":
			return "", nil, agent.ErrNotFound
		default:
			return "", nil, &modproto.LaunchError{AgentDir: dir, Msg: "private-marker"}
		}
	}})
	defer api.StopOperations()
	client := NewClient(serveUnix(t, api), token)
	if got, err := client.GlobalShellEnv(t.Context()); err != nil || !slices.Equal(got, want) {
		t.Error("wrong global environment")
	}
	if cwd, got, err := client.ScriptRuntime(t.Context(), "alice"); err != nil || cwd != dir || !slices.Equal(got, want) {
		t.Error("wrong agent environment")
	}
	for name, msg := range map[string]string{"missing": "agent not found", "broken": "could not prepare script environment"} {
		cwd, got, err := client.ScriptRuntime(t.Context(), name)
		assertEnvironmentError(t, cwd, got, err, msg)
	}
}

func assertEnvironmentError(t *testing.T, cwd string, env []string, err error, wantLaunch string) {
	t.Helper()
	var launch *modproto.LaunchError
	if err == nil || cwd != "" || env != nil || strings.Contains(fmt.Sprintf("%#v %v", err, err), "private-marker") {
		t.Fatal("accepted untrusted response, returned partial data or exposed a diagnostic")
	}
	if errors.As(err, &launch) != (wantLaunch != "") || launch != nil && (launch.AgentDir != "" || launch.Msg != wantLaunch) {
		t.Error("wrong environment failure classification or unsafe launch error")
	}
}

func envReply(raw string) string {
	return strings.Replace(envOK, "AA==", base64.StdEncoding.EncodeToString([]byte(raw)), 1)
}

func TestRuntimeEnvironmentUntrustedReplies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		reply  string
	}{
		{"duplicate", 200, `{"ok":false,"ok":true,"result":{"data":"AA=="}}`},
		{"mixed", 200, `{"ok":true,"error":{},"result":{"data":"AA=="}}`},
		{"trailing", 200, envOK + "{}"},
		{"missing", 200, ""},
		{"missing ok", 200, `{"result":{"data":"AA=="}}`},
		{"missing data", 200, `{"ok":true,"result":{}}`},
		{"null data", 200, `{"ok":true,"result":{"data":null}}`},
		{"array", 200, `{"ok":true,"result":{"data":[0]}}`},
		{"duplicate data", 200, `{"ok":true,"result":{"data":"AA==","\u0064ata":"AA=="}}`},
		{"folded data", 200, strings.Replace(envOK, "data", "Data", 1)},
		{"folded result", 200, strings.Replace(envOK, "result", "Result", 1)},
		{"malformed", 200, envOK[:len(envOK)-1]},
		{"status", 201, envOK},
		{"base64", 200, strings.Replace(envOK, "AA==", "!?", 1)},
		{"padding", 200, strings.Replace(envOK, "AA==", "AB==", 1)},
		{"newline", 200, strings.Replace(envOK, "AA==", `A\r\nA==`, 1)},
		{"no directory", 200, envReply("")},
		{"unexpected directory", 200, envReply("/private-marker\x00")},
		{"missing separator", 200, envReply("\x00A=private-marker")},
		{"empty name", 200, envReply("\x00A=ok\x00=private-marker\x00")},
		{"no equals", 200, envReply("\x00BAD\x00")},
		{"empty field", 200, envReply("\x00\x00")},
		{"truncated error", 422, envFailure + "{"},
		{"ambiguous failure", 422, strings.Replace(envFailure, `"ok"`, `"ok":true,"ok"`, 1)},
		{"mixed failure", 422, strings.Replace(envFailure, `"ok"`, `"result":null,"ok"`, 1)},
		{"folded error", 422, strings.Replace(envFailure, "error", "Error", 1)},
		{"duplicate code", 422, strings.Replace(envFailure, `"code"`, `"code":"other","code"`, 1)},
		{"folded code", 422, strings.Replace(envFailure, "code", "Code", 1)},
		{"missing message", 422, `{"ok":false,"error":{"code":"launch_failed"}}`},
		{"null message", 422, strings.Replace(envFailure, `"private-marker"`, "null", 1)},
		{"wrong message type", 422, strings.Replace(envFailure, `"private-marker"`, "42", 1)},
		{"invalid UTF8", 422, strings.Replace(envFailure, "private-marker", "\xff", 1)},
		{"unpaired surrogate", 422, strings.Replace(envFailure, "private-marker", `\udc80`, 1)},
		{"unexpected details", 422, strings.Replace(envFailure, `"code"`, `"details":{},"code"`, 1)},
		{"wrong code", 422, envMissing},
		{"wrong status", 503, envFailure},
		{"global missing", 404, envMissing},
		{"redirect", 307, "/second"},
		{"bad redirect", 302, "http://%private-marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := environmentStub(t, tc.status, tc.reply)
			got, err := client.GlobalShellEnv(t.Context())
			assertEnvironmentError(t, "", got, err, "")
		})
	}
	for _, key := range scriptproto.DaemonAccessEnv {
		client := environmentStub(t, 200, envReply("\x00"+key+"=private-marker\x00"))
		got, err := client.GlobalShellEnv(t.Context())
		assertEnvironmentError(t, "", got, err, "")
	}
	for _, tc := range []struct {
		status      int
		reply, want string
	}{
		{200, envReply("relative\x00"), ""},
		{200, envOK, ""},
		{404, envFailure, ""},
		{404, envMissing, "agent not found"},
		{422, envFailure, "could not prepare script environment"},
	} {
		cwd, got, err := environmentStub(t, tc.status, tc.reply).ScriptRuntime(t.Context(), "alice")
		assertEnvironmentError(t, cwd, got, err, tc.want)
	}
}

func environmentStub(t *testing.T, status int, reply string) *Client {
	t.Helper()
	return NewClient(serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != modproto.APIPrefix+"runtime/environment" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong request or followed redirect")
			return
		}
		if status/100 == 3 {
			w.Header().Set("Location", reply)
		}
		w.WriteHeader(status)
		io.WriteString(w, reply)
	})), "test")
}

func TestRuntimeEnvironmentLimits(t *testing.T) {
	t.Parallel()
	const size = modproto.MaxEnvironmentBytes
	const count = modproto.MaxEnvironmentEntries
	for _, extra := range []int{0, 1} {
		body := envReply("\x00X=" + strings.Repeat("x", size-4+extra) + "\x00")
		got, err := environmentStub(t, 200, body).GlobalShellEnv(t.Context())
		if extra == 0 {
			if err != nil || len(got) != 1 || len(got[0]) != size-2 {
				t.Error("rejected maximum payload")
			}
		} else {
			assertEnvironmentError(t, "", got, err, "")
		}

		body = envReply("\x00" + strings.Repeat("X=\x00", count+extra))
		got, err = environmentStub(t, 200, body).GlobalShellEnv(t.Context())
		if extra == 0 {
			if err != nil || len(got) != count {
				t.Error("rejected maximum entry count")
			}
		} else {
			assertEnvironmentError(t, "", got, err, "")
		}

		body = envOK + strings.Repeat(" ", modproto.MaxEnvironmentResponseBytes-len(envOK)+extra)
		got, err = environmentStub(t, 200, body).GlobalShellEnv(t.Context())
		if extra == 0 {
			if err != nil || got == nil || len(got) != 0 {
				t.Error("rejected maximum success body")
			}
		} else {
			assertEnvironmentError(t, "", got, err, "")
		}

		body = envFailure + strings.Repeat(" ", maxErrorBody-len(envFailure)+extra)
		got, err = environmentStub(t, 422, body).GlobalShellEnv(t.Context())
		want := "could not prepare script environment"
		if extra != 0 {
			want = ""
		}
		assertEnvironmentError(t, "", got, err, want)
	}
}

func TestRuntimeEnvironmentTransport(t *testing.T) {
	t.Parallel()
	client := NewClient(filepath.Join(t.TempDir(), "private-marker"), "test")
	got, err := client.GlobalShellEnv(t.Context())
	assertEnvironmentError(t, "", got, err, "")
	client = NewClient(serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected dispatch")
	})), "test")
	cwd, got, err := client.ScriptRuntime(t.Context(), "")
	assertEnvironmentError(t, cwd, got, err, "")
	client = NewClient(serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(envFailure)+1))
		w.WriteHeader(422)
		io.WriteString(w, envFailure)
	})), "test")
	got, err = client.GlobalShellEnv(t.Context())
	assertEnvironmentError(t, "", got, err, "")
}

func TestRuntimeEnvironmentCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	disconnected := make(chan struct{})
	client := NewClient(serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(422)
		io.WriteString(w, envFailure)
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-time.After(5 * time.Second):
		}
	})), "test")
	got, err := client.GlobalShellEnv(ctx)
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Error("caller cancellation lost")
	}
	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Error("handler did not see cancellation")
	}
}

func TestRuntimeEnvironmentDeadline(t *testing.T) {
	t.Parallel()
	for _, limit := range []time.Duration{time.Second, time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			var body operationBody
			client := operationClient(func(r *http.Request) (*http.Response, error) {
				body.hold(r, envFailure)
				return &http.Response{StatusCode: 422, Body: &body}, nil
			})
			start := time.Now()
			got, err := client.GlobalShellEnv(ctx)
			if !errors.Is(err, context.DeadlineExceeded) || got != nil || time.Since(start) != min(limit, 40*time.Second) || body.closes != 1 {
				t.Error("deadline or cleanup lost")
			}
		})
	}
}

func TestRuntimeEnvironmentRejectsUpgrade(t *testing.T) {
	t.Parallel()
	// A switched connection no longer obeys the HTTP request deadline.
	reader := strings.NewReader("unread")
	body := &operationBody{Reader: reader}
	client := operationClient(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 101, Body: body}, nil
	})
	got, err := client.GlobalShellEnv(t.Context())
	assertEnvironmentError(t, "", got, err, "")
	if body.closes != 1 || reader.Len() != len("unread") {
		t.Error("upgraded connection should be closed without reading")
	}
}
