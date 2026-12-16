package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func serveUnix(t *testing.T, h http.Handler) string {
	t.Helper()
	sock := filepath.Join(shortDir(t), "core.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	var wg sync.WaitGroup
	wg.Go(func() { srv.Serve(ln) })
	t.Cleanup(func() {
		srv.Close()
		wg.Wait()
	})
	return sock
}

func TestClientProjectionLists(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, reply string }{
		{"missing ok", `{"result":[]}`},
		{"failed", `{"ok":false,"result":[]}`},
		{"wrong ok type", `{"ok":"true","result":[]}`},
		{"mixed error", `{"ok":true,"result":[],"error":{}}`},
		{"null error", `{"ok":true,"result":[],"ERROR":null}`},
		{"duplicate ok", `{"ok":true,"result":[],"ok":true}`},
		{"conflicting ok", `{"OK":false,"ok":true,"result":[]}`},
		{"duplicate result", `{"ok":true,"result":[{"name":"a"}],"result":[]}`},
		{"conflicting result", `{"ok":true,"result":null,"Result":[]}`},
		{"trailing object", `{"ok":true,"result":[]}{}`},
		{"trailing junk", `{"ok":true,"result":[]}!`},
		{"missing result", `{"ok":true}`},
		{"null result", `{"ok":true,"result":null}`},
		{"null entry", `{"ok":true,"result":[{"name":"a"},null]}`},
		{"missing name", `{"ok":true,"result":[{}]}`},
		{"empty name", `{"ok":true,"result":[{"name":""}]}`},
		{"duplicate name", `{"ok":true,"result":[{"name":"a"},{"name":"b"},{"name":"a"}]}`},
		{"wrong type", `{"ok":true,"result":[{"name":"a"},{"name":42}]}`},
		{"malformed", `{"ok":true,"result":[`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.reply)
			}))
			client := NewClient(sock, "t")
			if got, err := client.Agents(t.Context()); err == nil || got != nil {
				t.Errorf("Agents = %#v, %v, want nil and an error", got, err)
			}
			if got, err := client.Groups(t.Context()); err == nil || got != nil {
				t.Errorf("Groups = %#v, %v, want nil and an error", got, err)
			}
		})
	}
}

func TestClientProjectionListAgentIdentity(t *testing.T) {
	t.Parallel()
	for _, fields := range []string{
		`"Name":"worker"`,
		`"name":"worker","na\u006de":"other"`,
		`"name":"worker","NAME":"other"`,
		`"name":"worker","incarnation":"old","incarnation":"new"`,
		`"name":"worker","Incarnation":"new"`,
		`"name":"worker","event_after":42,"Event_After":0`,
	} {
		t.Run(fields, func(t *testing.T) {
			sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"ok":true,"result":[{`+fields+`}]}`)
			}))
			if got, err := NewClient(sock, "t").Agents(t.Context()); err == nil || got != nil {
				t.Fatalf("ambiguous agent identity accepted: %+v, %v", got, err)
			}
		})
	}
}

func TestClientProjectionListExtraFields(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"result":[{"name":"a","future":{"error":true}}],"ok":true}`)
	}))
	client := NewClient(sock, "t")
	if got, err := client.Agents(t.Context()); err != nil || len(got) != 1 || got[0].Name != "a" {
		t.Errorf("Agents = %#v, %v", got, err)
	}
	if got, err := client.Groups(t.Context()); err != nil || len(got) != 1 || got[0].Name != "a" {
		t.Errorf("Groups = %#v, %v", got, err)
	}
}

func TestClientProjectionListErrors(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"ok":false,"error":{"code":"forbidden","message":"denied"}}`)
	}))
	client := NewClient(sock, "t")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, agentsErr := client.Agents(ctx)
	_, groupsErr := client.Groups(ctx)
	if !errors.Is(agentsErr, context.Canceled) || !errors.Is(groupsErr, context.Canceled) {
		t.Fatalf("Agents = %v, Groups = %v, want cancellation", agentsErr, groupsErr)
	}
	_, agentsErr = client.Agents(t.Context())
	_, groupsErr = client.Groups(t.Context())
	for _, err := range []error{agentsErr, groupsErr} {
		var ce *CoreError
		if !errors.As(err, &ce) || ce.Status != http.StatusForbidden || ce.Code != "forbidden" {
			t.Errorf("got %v, want 403 forbidden", err)
		}
	}
}

func TestIsUnreachable(t *testing.T) {
	t.Parallel()
	dir := shortDir(t)
	closed := NewClient(filepath.Join(dir, "none.sock"), "t")
	if _, err := closed.Agents(context.Background()); !IsUnreachable(err) || IsCursorExpired(err) {
		t.Fatalf("closed socket = %v, want unreachable", err)
	}
	failing := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	_, err := NewClient(failing, "t").Agents(context.Background())
	var ce *CoreError
	if IsUnreachable(err) || !errors.As(err, &ce) || ce.Status != 500 {
		t.Fatalf("500 = %v, want a CoreError that is not unreachable", err)
	}
	if IsUnreachable(nil) || IsUnreachable(errors.New("x")) {
		t.Fatal("IsUnreachable true for a non-transport error")
	}
	// A core client that has no connection yet is unreachable too, also
	// wrapped.
	if !IsUnreachable(ErrCoreNotReady) || !IsUnreachable(fmt.Errorf("send: %w", ErrCoreNotReady)) {
		t.Fatal("IsUnreachable false for ErrCoreNotReady")
	}
}

// The Tasks mailroom classifies an error by its CoreUnreachable and
// CoreMessage methods. Check agreement with IsUnreachable for a core that
// is not ready, a dial failure, a cancelled call and an answer.
func TestUnreachableByBehaviour(t *testing.T) {
	t.Parallel()
	byMethod := func(err error) bool {
		var u interface{ CoreUnreachable() bool }
		return errors.As(err, &u) && u.CoreUnreachable()
	}
	dir := shortDir(t)
	_, dialErr := NewClient(filepath.Join(dir, "none.sock"), "t").Agents(context.Background())
	hanging := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, cancelErr := NewClient(hanging, "t").Agents(ctx)
	failing := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	_, answerErr := NewClient(failing, "t").Agents(context.Background())
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"not ready", ErrCoreNotReady, true},
		{"wrapped not ready", fmt.Errorf("send: %w", ErrCoreNotReady), true},
		{"dial", dialErr, true},
		{"cancelled", cancelErr, false},
		{"answer", answerErr, false},
		{"plain", errors.New("x"), false},
	} {
		if got := IsUnreachable(c.err); got != c.want {
			t.Errorf("%s: IsUnreachable(%v) = %v; want %v", c.name, c.err, got, c.want)
		}
		if got := byMethod(c.err); got != c.want {
			t.Errorf("%s: CoreUnreachable(%v) = %v; want %v", c.name, c.err, got, c.want)
		}
	}
	if !errors.Is(fmt.Errorf("x: %w", ErrCoreNotReady), ErrCoreNotReady) {
		t.Fatal("errors.Is no longer finds ErrCoreNotReady")
	}
	var m interface{ CoreMessage() string }
	if !errors.As(answerErr, &m) || !strings.Contains(m.CoreMessage(), "boom") {
		t.Fatalf("answer %v has no CoreMessage with the core's message", answerErr)
	}
}

// error.details of an answer reaches CoreError.Details; first_seq stays in
// FirstSeq too.
func TestCoreErrorCarriesDetails(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"ok":false,"error":{"code":"launch_failed","message":"load agent secrets: x","details":{"agent_dir":"/a","first_seq":4}}}`)
	}))
	_, err := NewClient(sock, "t").Runtime(context.Background(), "alice", modproto.RuntimeRequest{Argv: []string{"true"}})
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 422 || ce.Code != modproto.CodeLaunchFailed || ce.Msg != "load agent secrets: x" ||
		ce.Details["agent_dir"] != "/a" || ce.FirstSeq != 4 {
		t.Fatalf("err = %#v", err)
	}
}

// Handover asks for a page with the cursor and the limit as query values and
// decodes next and more.
func TestClientHandoverSendsCursorAndLimit(t *testing.T) {
	t.Parallel()
	got := make(chan string, 1)
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"rows":[{"id":"a"}],"done":false,"next":7,"more":true}}`)
	}))
	page, err := NewClient(sock, "t").Handover(context.Background(), "script_runs", 3, 500)
	if err != nil || len(page.Rows) != 1 || page.Next != 7 || !page.More {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if q := <-got; q != "/api/module/v1/handover/script_runs?after=3&limit=500" {
		t.Fatalf("request = %s", q)
	}
}

// A 409 handover_restarted answer is told apart from other errors.
func TestClientHandoverRestarted(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"ok":false,"error":{"code":"handover_restarted","message":"table script_runs changed its row order since the first page; read it again from the first page"}}`)
	}))
	_, err := NewClient(sock, "t").Handover(context.Background(), "script_runs", 3, 500)
	if !IsHandoverRestarted(err) || IsCursorExpired(err) || IsUnreachable(err) {
		t.Fatalf("err = %v, want handover_restarted", err)
	}
	other := &CoreError{Status: http.StatusConflict, Code: "inbox_full"}
	if IsHandoverRestarted(other) || IsHandoverRestarted(nil) {
		t.Fatal("another 409 or no error counts as handover_restarted")
	}
}

// A 404 not_found answer is told apart by status and code together: the
// same status with another code, the same code with another status, a
// lookalike message and no error are none of it.
func TestIsNotFound(t *testing.T) {
	t.Parallel()
	notFound := &CoreError{Status: http.StatusNotFound, Code: "not_found", Msg: "agent gone does not exist"}
	wrapped := fmt.Errorf("get agent for task goals: %w", notFound)
	if !IsNotFound(notFound) || !IsNotFound(wrapped) {
		t.Fatalf("IsNotFound(%v) = false; want true for the 404 not_found answer and its wrapping", wrapped)
	}
	for _, err := range []error{
		nil,
		&CoreError{Status: http.StatusNotFound, Code: "capability_disabled", Msg: "nope"},
		&CoreError{Status: http.StatusConflict, Code: "not_found", Msg: "nope"},
		errors.New("core answered 404 not_found: agent gone does not exist"),
		ErrCoreNotReady,
	} {
		if IsNotFound(err) {
			t.Fatalf("IsNotFound(%v) = true; want false", err)
		}
	}
}

// TestSetAILimitsReturnsZeroWithAnError: an answer of PUT ai/limits that
// cannot be read returns 0 changed together with the error, not the part
// of the answer that was read.
func TestSetAILimitsReturnsZeroWithAnError(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "core.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"result":{"changed":3,"limits":"many"}}`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	changed, err := NewClient(sock, "tok").SetAILimits(context.Background(), nil)
	if err == nil || changed != 0 {
		t.Fatalf("SetAILimits = %d, %v; want 0 with an error", changed, err)
	}
}

// SetIterationFocus posts the request to iterations/focus and decodes the
// answer.
func TestClientSetIterationFocus(t *testing.T) {
	t.Parallel()
	got := make(chan string, 1)
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- r.Method + " " + r.URL.Path + " " + string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"leases":1,"set":{"key":false,"labels":true}}}`)
	}))
	req := modproto.IterationFocusRequest{Agent: "alice", Iteration: "alice-1", Key: "DEV-2",
		Labels: modproto.IterationLabels{TaskID: "DEV-2", EpicID: "DEV-1"}}
	res, err := NewClient(sock, "t").SetIterationFocus(context.Background(), req)
	if err != nil || res != (modproto.IterationFocusResponse{Leases: 1, Set: modproto.IterationFocusParts{Labels: true}}) {
		t.Fatalf("SetIterationFocus = %+v, %v", res, err)
	}
	want := `POST /api/module/v1/iterations/focus {"agent":"alice","iteration":"alice-1","key":"DEV-2","labels":{"task_id":"DEV-2","epic_id":"DEV-1"}}`
	if q := <-got; q != want {
		t.Fatalf("request = %s; want %s", q, want)
	}
}

func TestClientHandoverNumbers(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("after") != "0" || q.Get("include_sequence") != "1" {
			t.Errorf("first page query = %s", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"rows":[{"id":9007199254740993,"fraction":-1.25,"text":"123","missing":null}],"next":9007199254740993,"sequence":9007199254740993}}`)
	}))
	page, err := NewClient(sock, "t").Handover(t.Context(), "scripts", 0, 1)
	want := []map[string]any{{"id": json.Number("9007199254740993"), "fraction": json.Number("-1.25"), "text": "123", "missing": nil}}
	if err != nil || !reflect.DeepEqual(page.Rows, want) || page.Next != 9007199254740993 || page.Sequence == nil || *page.Sequence != 9007199254740993 {
		t.Fatalf("page = %#v, %v", page, err)
	}
}

func TestClientHandoverResult(t *testing.T) {
	t.Parallel()
	fetch := func(t *testing.T, status int, body string) (modproto.HandoverResponse, error) {
		t.Helper()
		sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
		return NewClient(sock, "t").Handover(t.Context(), "scripts", 0, 1)
	}
	empty := []map[string]any{}
	zero := int64(0)
	for _, tc := range []struct {
		name, body string
		want       modproto.HandoverResponse
	}{
		{"old core", `{"ok":true,"result":{"rows":[{"id":"a"}],"next":1}}`, modproto.HandoverResponse{Rows: []map[string]any{{"id": "a"}}, Next: 1}},
		{"zero", `{"ok":true,"result":{"rows":[],"sequence":0}}`, modproto.HandoverResponse{Rows: empty, Sequence: &zero}},
		{"done", `{"ok":true,"result":{"rows":[],"done":true,"next":0,"more":false}}`, modproto.HandoverResponse{Rows: empty, Done: true}},
		{"empty", `{"ok":true,"result":{"rows":[]}}`, modproto.HandoverResponse{Rows: empty}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := fetch(t, http.StatusOK, tc.body)
			if err != nil || !reflect.DeepEqual(page, tc.want) {
				t.Fatalf("page = %#v, %v", page, err)
			}
		})
	}
	for name, body := range map[string]string{
		"missing result": `{"ok":true}`,
		"null result":    `{"ok":true,"result":null}`,
		"missing rows":   `{"ok":true,"result":{"next":42}}`,
		"null rows":      `{"ok":true,"result":{"rows":null,"done":true}}`,
		"object rows":    `{"ok":true,"result":{"rows":{"id":"sentinel"}}}`,
		"bad sequence":   `{"ok":true,"result":{"rows":[{"id":"sentinel"}],"sequence":"sentinel"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			page, err := fetch(t, http.StatusOK, body)
			if err == nil || strings.Contains(err.Error(), "sentinel") || !reflect.DeepEqual(page, modproto.HandoverResponse{}) {
				t.Fatal("expected a zero page and an error without payload data")
			}
		})
	}
	t.Run("forbidden", func(t *testing.T) {
		_, err := fetch(t, http.StatusForbidden, `{"ok":false,"error":{"code":"forbidden","message":"denied"}}`)
		var ce *CoreError
		if !errors.As(err, &ce) || ce.Status != http.StatusForbidden || ce.Code != "forbidden" {
			t.Fatalf("err = %#v", err)
		}
	})
}

func TestRegistrationConfirmation(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"mail/addresses", "ai/limits"} {
		t.Run(path, func(t *testing.T) {
			result := `{"addresses":0}`
			bad := []string{`{"addresses":1}`, `{"addresses":null}`, `{"addresses":0,"addresses":0}`}
			if path == "ai/limits" {
				result = `{"limits":0,"changed":0}`
				bad = []string{`{"limits":1,"changed":0}`, `{"limits":0}`, `{"limits":0,"changed":null}`, `{"limits":0,"changed":-1}`, `{"limits":null,"changed":0}`}
			}
			replies := make(chan string, 1)
			sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "PUT" || r.URL.Path != modproto.APIPrefix+path {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				reply := <-replies
				if reply == "201" {
					w.WriteHeader(201)
					reply = `{"ok":true,"result":` + result + `}`
				}
				_, _ = io.WriteString(w, reply)
			}))
			client := NewClient(sock, "token")
			call := func(reply string) error {
				replies <- reply
				if path == "mail/addresses" {
					return client.SetMailAddresses(t.Context(), nil)
				}
				_, err := client.SetAILimits(t.Context(), nil)
				return err
			}
			ok := `{"ok":true,"result":` + result + `}`
			if err := call(ok); err != nil {
				t.Fatal(err)
			}
			for _, reply := range []string{"201", ok + "{}", `{"result":` + result + `}`, `{"ok":false,"result":` + result + `}`, `{"ok":true,"result":{}}`} {
				if err := call(reply); err == nil {
					t.Errorf("accepted %s", reply)
				}
			}
			for _, fields := range bad {
				if err := call(`{"ok":true,"result":` + fields + `}`); err == nil {
					t.Errorf("accepted %s", fields)
				}
			}
			if err := call(ok[:len(ok)-1]); !IsUnreachable(err) {
				t.Errorf("lost reply = %v", err)
			}
		})
	}
}

// Keep Unix socket paths below the platform length limit even for long test names.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sdk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestPublishEventReceipt(t *testing.T) {
	for _, reply := range []string{`{"seq":1}`, `{"seq":0}`, `{"seq":1,"seq":2}`, `{}`} {
		sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != modproto.APIPrefix+"events" {
				t.Error(r.Method, r.URL)
			}
			fmt.Fprintf(w, `{"ok":true,"result":%s}`, reply)
		}))
		out, err := NewClient(sock, "token").PublishEvent(t.Context(), modproto.PublishEventRequest{ID: "abc", Type: "module.one.ready", Data: map[string]any{}})
		if (err == nil) != (reply == `{"seq":1}`) || err == nil && out.Seq != 1 {
			t.Error(reply, out, err)
		}
	}
}

func TestPublicEventDelivery(t *testing.T) {
	const row = `{"seq":5,"id":"job-1","version":2,"type":"module.one.ready","ts":"2026-12-16T00:00:00Z","agent":"","data":{"n":9007199254740993,"keys":[]}}`
	var e modproto.Event
	if !decodeEventRow([]byte(row), &e) || e.ID != "job-1" || e.Version != 2 || e.Data["n"] != json.Number("9007199254740993") || !reflect.DeepEqual(e.Data["keys"], []any{}) {
		t.Fatal(e)
	}
	for _, bad := range []string{strings.Replace(row, `"id":"job-1",`, "", 1), strings.Replace(row, `"version":2`, `"version":0`, 1), strings.Replace(row, `"n":`, `"n":1,"n":`, 1), strings.Replace(row, "module.one.ready", "agent.removed", 1)} {
		if decodeEventRow([]byte(bad), &modproto.Event{}) {
			t.Error(bad)
		}
	}
}
