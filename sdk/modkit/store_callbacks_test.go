package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	agentBuilt      = `{"ok":true,"result":{"name":"demo","tag":"1.0.0","tags":["1.0.0","latest"],"digest":"abc","layers":0}}`
	callbackDone    = `{"ok":true,"result":{"completed":true}}`
	callbackRefused = `{"ok":false,"error":{"code":"build_failed","message":"bad module","details":{"id":9007199254740993}}}`
)

func storeCallbackClient(t *testing.T, path, body string, reply http.HandlerFunc) *Client {
	t.Helper()
	var calls atomic.Int32
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 || r.Method != "POST" || r.RequestURI != modproto.APIPrefix+path ||
			r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request %s %s or headers", r.Method, r.RequestURI)
			return
		}
		if got, err := io.ReadAll(r.Body); err != nil || string(got) != body {
			t.Errorf("body=%s err=%v", got, err)
		}
		w.Header().Set("Content-Type", "application/json")
		reply(w, r)
	}))
	t.Cleanup(func() {
		if n := calls.Load(); n != 1 {
			t.Errorf("got %d attempts, want one", n)
		}
	})
	return NewClient(sock, "test-token")
}

func TestStoreCallbacksUnix(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, body, reply string
		call              func(context.Context, *Client) error
	}{
		{"images/agent-build", `{"agent":"alice","name":"demo","tag":"","path":"./src"}`, agentBuilt, func(ctx context.Context, c *Client) error {
			got, err := c.BuildAgentImage(ctx, modproto.AgentImageBuildRequest{Agent: "alice", Name: "demo", Path: "./src"})
			want := modproto.AgentImageBuildResult{Name: "demo", Tag: "1.0.0", Tags: []string{"1.0.0", "latest"}, Digest: "abc"}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("build got %+v, want %+v", got, want)
			}
			return err
		}},
		{"images/auto-build", `{"selector":"team/demo"}`, callbackDone, func(ctx context.Context, c *Client) error {
			return c.BuildAutoImage(ctx, "team/demo")
		}},
		{"stores/removed", `{"name":"alias","source":"/local/src/"}`, callbackDone, func(ctx context.Context, c *Client) error {
			return c.StoreRemoved(ctx, modproto.StoreRemovedRequest{Name: "alias", Source: "/local/src/"})
		}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			c := storeCallbackClient(t, tc.path, tc.body, func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, tc.reply)
			})
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			tr := c.http.Transport
			c.http.Transport = readTransport(func(r *http.Request) (*http.Response, error) {
				d, ok := r.Context().Deadline()
				caller, _ := ctx.Deadline()
				if tc.path == "stores/removed" {
					if !ok || time.Until(d) <= 0 || time.Until(d) > 30*time.Second {
						t.Errorf("removal deadline %v", d)
					}
				} else if !d.Equal(caller) {
					t.Errorf("build deadline %v, want caller deadline %v", d, caller)
				}
				return tr.RoundTrip(r)
			})
			if err := tc.call(ctx, c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func callbackReply(status int, body string) *http.Response {
	resp := readReply(status, body)
	resp.Header = http.Header{"Content-Type": {"application/json"}}
	return resp
}

func TestStoreCallbackRefusal(t *testing.T) {
	t.Parallel()
	c := readClient(t, "images/auto-build", callbackReply(409, callbackRefused))
	err := c.BuildAutoImage(t.Context(), "team/demo")
	var refusal *modproto.ServiceError
	if !errors.As(err, &refusal) || errors.Is(err, ErrStoreCallbackUnknown) ||
		refusal.Status != 409 || refusal.Code != "build_failed" || refusal.Msg != "bad module" ||
		refusal.Data["id"] != json.Number("9007199254740993") {
		t.Fatalf("wrong service error %#v", err)
	}
}

func checkUnknownCallback(t *testing.T, err error) {
	t.Helper()
	var refusal *modproto.ServiceError
	if !errors.Is(err, ErrStoreCallbackUnknown) || errors.As(err, &refusal) || IsUnreachable(err) {
		t.Fatalf("expected unknown outcome, got %v", err)
	}
}

func TestStoreCallbackUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		reply  string
	}{
		{"lost", 0, ""},
		{"wrong media", 200, callbackDone},
		{"redirect", 307, callbackRefused},
		{"truncated", 200, callbackDone},
		{"partial", 206, callbackDone},
		{"missing", 200, `{"ok":true,"result":{}}`},
		{"incomplete", 200, `{"ok":true,"result":{"completed":false}}`},
		{"duplicate", 200, `{"ok":true,"result":{"completed":true,"completed":true}}`},
		{"trailing", 200, callbackDone + " {}"},
		{"malformed refusal", 409, callbackRefused + " {}"},
		{"oversized refusal", 409, callbackRefused + strings.Repeat(" ", modproto.MaxServiceErrorBody)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := storeCallbackClient(t, "images/auto-build", `{"selector":"team/demo"}`, func(w http.ResponseWriter, r *http.Request) {
				switch tc.name {
				case "wrong media":
					w.Header().Set("Content-Type", "text/plain")
				case "lost":
					panic(http.ErrAbortHandler)
				case "redirect":
					w.Header().Set("Location", "/other")
				case "truncated":
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.reply)+1))
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.reply)
			})
			checkUnknownCallback(t, c.BuildAutoImage(t.Context(), "team/demo"))
		})
	}
}

func TestStoreCallbackBuildResult(t *testing.T) {
	t.Parallel()
	single := strings.Replace(agentBuilt, `,"latest"`, "", 1)
	for _, tc := range []struct {
		name, tag, body string
		wantTags        []string
	}{
		{"missing layers", "", strings.Replace(agentBuilt, `,"layers":0`, "", 1), nil},
		{"wrong name", "", strings.Replace(agentBuilt, "demo", "other", 1), nil},
		{"wrong single tag", "stable", single, nil},
		{"extra tag", "1.0.0", agentBuilt, nil},
		{"matching single tag", "1.0.0", single, []string{"1.0.0"}},
		{"unversioned default", "", strings.ReplaceAll(single, "1.0.0", "latest"), []string{"latest"}},
		{"versioned default", "", agentBuilt, []string{"1.0.0", "latest"}},
		{"missing latest", "", single, nil},
		{"wrong second tag", "", strings.Replace(agentBuilt, "latest", "stable", 1), nil},
		{"duplicate latest", "", strings.ReplaceAll(agentBuilt, "1.0.0", "latest"), nil},
		{"extra default tag", "", strings.Replace(agentBuilt, `"latest"`, `"latest","stable"`, 1), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readClient(t, "images/agent-build", callbackReply(200, tc.body))
			req := modproto.AgentImageBuildRequest{Agent: "alice", Name: "demo", Tag: tc.tag, Path: "./src"}
			got, err := c.BuildAgentImage(t.Context(), req)
			if tc.wantTags != nil {
				want := modproto.AgentImageBuildResult{Name: req.Name, Tag: tc.wantTags[0], Tags: tc.wantTags, Digest: "abc"}
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v, %v, want %+v", got, err, want)
				}
				return
			}
			checkUnknownCallback(t, err)
			if !reflect.DeepEqual(got, modproto.AgentImageBuildResult{}) {
				t.Fatalf("returned partial result %+v", got)
			}
		})
	}
}

func TestStoreCallbackCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := storeCallbackClient(t, "stores/removed", `{"name":"alias","source":"/local/src"}`, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	req := modproto.StoreRemovedRequest{Name: "alias", Source: "/local/src"}
	err := c.StoreRemoved(ctx, req)
	checkUnknownCallback(t, err)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
	if err = c.StoreRemoved(ctx, req); !errors.Is(err, context.Canceled) || errors.Is(err, ErrStoreCallbackUnknown) {
		t.Fatalf("pre-cancelled call: %v", err)
	}
}
