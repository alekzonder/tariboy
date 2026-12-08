package modkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

type fakeSender struct{ letters []mail.Letter }

func (f *fakeSender) Send(l mail.Letter) ([]mail.Letter, error) {
	f.letters = append(f.letters, l)
	return []mail.Letter{l}, nil
}

type fakeAgents struct{}

func (fakeAgents) ListAgents() ([]modproto.AgentView, error) {
	return []modproto.AgentView{{Name: "alice", Enabled: true, Group: "g", Image: "img"}}, nil
}

func (fakeAgents) GetAgent(name string) (modproto.AgentView, bool, error) {
	if name != "alice" {
		return modproto.AgentView{}, false, nil
	}
	return modproto.AgentView{Name: "alice", Enabled: true, Group: "g", Image: "img"}, true, nil
}

// coreFixture is a real moduleapi.API with a real event log behind a unix
// socket, and a Client of it.
type coreFixture struct {
	client *Client
	store  *store.Store
	log    *modevents.Log
	sender *fakeSender
	socket string
}

func serveUnix(t *testing.T, h http.Handler) string {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "core.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func newCoreFixture(t *testing.T) *coreFixture {
	t.Helper()
	st := storetest.Open(t)
	log := modevents.New(st)
	reg := plugins.NewTokenRegistry(nil)
	tok, err := reg.Mint(plugins.Identity{Name: "scripts", Protocol: 2,
		Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermEventsRead},
		Send:        true, Senders: []string{"system:scripts"},
		Events: []string{modproto.EventAgentCreated, modproto.EventAgentRemoved}})
	if err != nil {
		t.Fatal(err)
	}
	f := &coreFixture{store: st, log: log, sender: &fakeSender{}}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Mail: f.sender, Agents: fakeAgents{}, Events: log,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	f.socket = serveUnix(t, api)
	f.client = NewClient(f.socket, tok)
	return f
}

func (f *coreFixture) addEvent(t *testing.T, typ, agent string) {
	t.Helper()
	if _, err := f.store.DB.Exec(`INSERT INTO module_events(type,agent,ts) VALUES (?,?,'2026-12-08T00:00:00Z')`, typ, agent); err != nil {
		t.Fatal(err)
	}
	f.log.Notify()
}

func TestClientAgainstModuleAPI(t *testing.T) {
	t.Parallel()
	f := newCoreFixture(t)
	ctx := context.Background()

	agents, err := f.client.Agents(ctx)
	if err != nil || len(agents) != 1 || agents[0].Name != "alice" {
		t.Fatalf("Agents = %v, %v", agents, err)
	}
	one, err := f.client.Agent(ctx, "alice")
	if err != nil || one.Image != "img" {
		t.Fatalf("Agent = %v, %v", one, err)
	}
	_, err = f.client.Agent(ctx, "ghost")
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 404 || IsUnreachable(err) {
		t.Fatalf("Agent(ghost) = %v, want a 404 CoreError", err)
	}
	if err := f.client.SendMail(ctx, modproto.MailSendRequest{From: "system:scripts", To: "alice", Subject: "s", Text: "t", Kind: "script.result"}); err != nil {
		t.Fatalf("SendMail: %v", err)
	}
	if len(f.sender.letters) != 1 {
		t.Fatalf("letters = %v", f.sender.letters)
	}
	// A permission the token lacks is a 403 CoreError.
	if _, err := f.client.Runtime(ctx, "alice", modproto.RuntimeRequest{Argv: []string{"true"}}); !errors.As(err, &ce) || ce.Status != 403 || ce.Code != "forbidden" {
		t.Fatalf("Runtime = %v, want 403 forbidden", err)
	}
	bad := NewClient(f.socket, "wrong")
	if _, err := bad.Agents(ctx); !errors.As(err, &ce) || ce.Status != 401 {
		t.Fatalf("bad token = %v, want 401", err)
	}
}

func TestClientEventsAndExpiry(t *testing.T) {
	t.Parallel()
	f := newCoreFixture(t)
	ctx := context.Background()
	for range 4 {
		f.addEvent(t, modproto.EventAgentCreated, "a")
	}
	evs, err := f.client.Events(ctx, 1, []string{modproto.EventAgentCreated}, 0)
	if err != nil || len(evs) != 3 || evs[0].Seq != 2 {
		t.Fatalf("Events = %v, %v", evs, err)
	}
	if _, err := f.store.DB.Exec(`DELETE FROM module_events WHERE seq <= 2`); err != nil {
		t.Fatal(err)
	}
	_, err = f.client.Events(ctx, 0, nil, 0)
	var ce *CoreError
	if !IsCursorExpired(err) || !errors.As(err, &ce) || ce.FirstSeq != 3 || IsUnreachable(err) {
		t.Fatalf("Events(0) = %v, want cursor_expired with first_seq 3", err)
	}
	if _, err := f.client.Events(ctx, 2, []string{"nope"}, 0); !errors.As(err, &ce) || ce.Status != 403 {
		t.Fatalf("undeclared type = %v, want 403", err)
	}
}

func TestClientEventsLongPollWakes(t *testing.T) {
	t.Parallel()
	f := newCoreFixture(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		f.addEvent(t, modproto.EventAgentRemoved, "a")
	}()
	start := time.Now()
	evs, err := f.client.Events(context.Background(), 0, nil, 20*time.Second)
	if err != nil || len(evs) != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("Events = %v, %v after %s", evs, err, time.Since(start))
	}
}

func TestIsUnreachable(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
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
