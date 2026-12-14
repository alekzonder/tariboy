package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// fakeSender keeps the letters it is given and the matches it is asked for;
// ListMatching answers listed.
type fakeSender struct {
	mu      sync.Mutex
	letters []mail.Letter
	closes  []mail.Match
	notes   []string
	lists   []mail.Match
	listed  []mail.Letter
}

func (f *fakeSender) Send(l mail.Letter) ([]mail.Letter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.letters = append(f.letters, l)
	l.ID, l.Seq, l.CreatedAt = "m-1", 1, "2026-12-09T00:00:00.000000000Z"
	return []mail.Letter{l}, nil
}

func (f *fakeSender) CloseMatching(m mail.Match, note string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes, f.notes = append(f.closes, m), append(f.notes, note)
	return 2, nil
}

func (f *fakeSender) ListMatching(m mail.Match) ([]mail.Letter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, m)
	return f.listed, nil
}

type fakeAgents struct{}

func (fakeAgents) ListAgents() ([]modproto.AgentView, error) {
	return []modproto.AgentView{{Name: "alice", Enabled: true, Group: "g", Image: "img", GoalConfigRevision: 1<<53 + 1}}, nil
}

func (fakeAgents) GetAgent(name string) (modproto.AgentView, bool, error) {
	if name != "alice" {
		return modproto.AgentView{}, false, nil
	}
	return modproto.AgentView{Name: "alice", Enabled: true, Group: "g", Image: "img"}, true, nil
}
func (fakeAgents) ListGroups() ([]modproto.GroupView, error) { return nil, nil }
func (fakeAgents) RecentIterations(string) ([]modproto.IterationView, error) {
	return nil, nil
}
func (fakeAgents) TerminalIterations(string) ([]modproto.IterationView, error) {
	return nil, nil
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
	var wg sync.WaitGroup
	wg.Go(func() { srv.Serve(ln) })
	t.Cleanup(func() {
		srv.Close()
		wg.Wait()
	})
	return sock
}

func newCoreFixture(t *testing.T) *coreFixture {
	t.Helper()
	st := storetest.Open(t)
	log := modevents.New(st)
	reg := plugins.NewTokenRegistry(nil)
	tok, err := reg.Mint(plugins.Identity{Name: "scripts", Protocol: 2,
		Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermEventsRead,
			modproto.PermMailClose, modproto.PermMailRead},
		Send: true, Senders: []string{"system:scripts"}, LegacyKeyPrefixes: []string{"script-run:"},
		Kinds:  []string{"script.result", "script.notice"},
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
	if err != nil || len(agents) != 1 || agents[0].Name != "alice" || agents[0].GoalConfigRevision != 1<<53+1 {
		t.Fatalf("Agents = %v, %v", agents, err)
	}
	groups, err := f.client.Groups(ctx)
	if err != nil || groups == nil || len(groups) != 0 {
		t.Fatalf("Groups = %#v, %v, want an empty list", groups, err)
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
	if _, err := f.client.SendMail(ctx, modproto.MailSendRequest{From: "system:scripts", To: "alice", Subject: "s", Text: "t", Kind: "script.result"}); err != nil {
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

func TestClientEmptyProjectionLists(t *testing.T) {
	t.Parallel()
	client, _, _ := newAgentProjectionClient(t)
	if got, err := client.Agents(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Agents = %#v, %v, want an empty list", got, err)
	}
	if got, err := client.Groups(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Groups = %#v, %v, want an empty list", got, err)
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

func TestClientProjectAgentFieldIncarnation(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	const boundary = 1<<53 + 1
	if _, err := st.DB.Exec(`INSERT INTO module_events(seq,type,agent,ts,data) VALUES (?, 'agent.created', 'prior', 't', '{}')`, boundary); err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := st.DB.QueryRow(`SELECT incarnation FROM agent_identities WHERE name='alice'`).Scan(&id); err != nil || id == "" {
		t.Fatalf("stored incarnation = %q, %v", id, err)
	}
	tokens := plugins.NewTokenRegistry(nil)
	tok, err := tokens.Mint(plugins.Identity{
		Name: "tasks", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermAgentsRead, modproto.PermAgentsFields},
		AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := moduleapi.New(moduleapi.Config{
		Tokens: tokens, Fields: as, Agents: moduleapi.NewStoreReader(as, nil),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client := NewClient(serveUnix(t, a), tok)
	one, err := client.Agent(t.Context(), "alice")
	if err != nil || one.Incarnation != id || one.EventAfter != boundary {
		t.Fatalf("Agent = %+v, %v, want incarnation %q after %d", one, err, id, boundary)
	}
	list, err := client.Agents(t.Context())
	if err != nil || len(list) != 1 || list[0] != one {
		t.Fatalf("Agents = %+v, %v, want [%+v]", list, err, one)
	}
	const delivered = "2026-12-11T10:00:00.123456789Z"
	req := modproto.AgentFieldProjectionRequest{
		Value: "TASK-42", LastDeliveryAt: delivered, GoalConfigRevision: 0,
	}
	view, err := client.ProjectAgentField(context.Background(), "alice", modproto.AgentFieldCurrentGoalTaskKey, req)
	if err != nil {
		t.Fatal(err)
	}
	if view.Incarnation != id || view.EventAfter != boundary {
		t.Fatalf("projected identity = %+v, want incarnation %q after %d", view, id, boundary)
	}
	if view.CurrentGoalTaskKey != "TASK-42" || view.LastGoalDeliveryAt != delivered || view.GoalConfigRevision != 0 {
		t.Fatalf("ProjectAgentField = %+v", view)
	}
	stored, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	if stored.CurrentGoalTaskKey != "TASK-42" || stored.LastGoalDeliveryAt != delivered {
		t.Fatalf("stored projection = %+v", stored)
	}

	// Recreate the same name and revision. A late write must leave both
	// columns alone, even if it would change only the delivery time.
	if err := as.Delete("alice"); err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	next, err := client.Agent(t.Context(), "alice")
	if err != nil || next.Incarnation == one.Incarnation || next.GoalConfigRevision != one.GoalConfigRevision {
		t.Fatalf("replacement = %+v, %v", next, err)
	}
	const (
		field = modproto.AgentFieldCurrentGoalTaskKey
		stamp = "2026-12-11T11:00:00.987654321Z"
	)
	current := modproto.AgentFieldProjectionRequest{
		Value: "TASK-current", LastDeliveryAt: stamp,
		GoalConfigRevision: next.GoalConfigRevision, Incarnation: next.Incarnation,
	}
	for _, stale := range []modproto.AgentFieldProjectionRequest{
		req,
		{GoalConfigRevision: one.GoalConfigRevision},
		{Value: current.Value, LastDeliveryAt: delivered, GoalConfigRevision: one.GoalConfigRevision},
	} {
		want, err := client.ProjectAgentField(t.Context(), "alice", field, current)
		if err != nil || want.Incarnation != next.Incarnation || want.CurrentGoalTaskKey != current.Value || want.LastGoalDeliveryAt != stamp {
			t.Fatalf("current projection = %+v, %v", want, err)
		}
		stale.Incarnation = one.Incarnation
		got, err := client.ProjectAgentField(t.Context(), "alice", field, stale)
		var conflict *CoreError
		if !errors.As(err, &conflict) || conflict.Status != http.StatusConflict || conflict.Code != "projection_conflict" ||
			conflict.Msg != "agent alice Goal configuration changed; reload and retry" || got != (modproto.AgentView{}) {
			t.Errorf("stale projection %+v = %+v, %v", stale, got, err)
		}
		after, err := client.Agent(t.Context(), "alice")
		if err != nil || after != want {
			t.Errorf("replacement after stale write = %+v, %v, want %+v", after, err, want)
		}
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
	dir := testutil.ShortDir(t)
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
		&CoreError{Status: http.StatusNotFound, Code: "plugin_disabled", Msg: "nope"},
		&CoreError{Status: http.StatusConflict, Code: "not_found", Msg: "nope"},
		errors.New("core answered 404 not_found: agent gone does not exist"),
		ErrCoreNotReady,
	} {
		if IsNotFound(err) {
			t.Fatalf("IsNotFound(%v) = true; want false", err)
		}
	}
}

// SendMail decodes the letters the core wrote.
func TestClientSendMailReturnsLetters(t *testing.T) {
	t.Parallel()
	f := newCoreFixture(t)
	res, err := f.client.SendMail(context.Background(), modproto.MailSendRequest{From: "system:scripts", To: "agent:alice",
		Subject: "s", Text: "t", Kind: "script.result", Data: map[string]any{"run": "r-1"}, Notice: true})
	if err != nil || len(res.Letters) != 1 {
		t.Fatalf("SendMail = %+v, %v", res, err)
	}
	want := modproto.Letter{ID: "m-1", Seq: 1, From: "system:scripts", To: "agent:alice", Subject: "s", Body: "t",
		Kind: "script.result", Data: map[string]any{"run": "r-1"}, CreatedAt: "2026-12-09T00:00:00.000000000Z"}
	if !reflect.DeepEqual(res.Letters[0], want) {
		t.Fatalf("letter = %+v; want %+v", res.Letters[0], want)
	}
}

// InboxFullLetter returns the dead letter of a 409 inbox_full answer, and
// nothing for any other error.
func TestInboxFullLetter(t *testing.T) {
	t.Parallel()
	dead := mail.Letter{ID: "m-9", Seq: 9, From: "system:scripts", To: "agent:alice", Kind: "script.result",
		Data: map[string]any{"run": "r-1"}, NeedsReply: true, CreatedAt: "c", AnsweredAt: "c", DeadAt: "c",
		DeadReason: mail.DeadQueueLimit}
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		api.WriteErrData(w, http.StatusConflict, modproto.CodeInboxFull, "the inbox of agent:alice is full; the letter is stored dead",
			map[string]any{"letter": dead})
	}))
	_, err := NewClient(sock, "t").SendMail(context.Background(), modproto.MailSendRequest{To: "agent:alice"})
	got, ok := InboxFullLetter(err)
	want := modproto.Letter{ID: "m-9", Seq: 9, From: "system:scripts", To: "agent:alice", Kind: "script.result",
		Data: map[string]any{"run": "r-1"}, NeedsReply: true, CreatedAt: "c", AnsweredAt: "c", DeadAt: "c",
		DeadReason: mail.DeadQueueLimit}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("InboxFullLetter = %+v, %v; want %+v", got, ok, want)
	}
	for _, other := range []error{nil, errors.New("x"), &CoreError{Status: http.StatusConflict, Code: "handover_restarted"},
		&CoreError{Status: http.StatusConflict, Code: modproto.CodeInboxFull}} {
		if _, ok := InboxFullLetter(other); ok {
			t.Errorf("InboxFullLetter(%v) = true", other)
		}
	}
}

// CloseMail and Letters carry their arguments to the core and decode the
// answers.
func TestClientCloseAndLetters(t *testing.T) {
	t.Parallel()
	f := newCoreFixture(t)
	ctx := context.Background()
	n, err := f.client.CloseMail(ctx, modproto.MailCloseRequest{Kinds: []string{"script.result"}, To: "agent:alice",
		Data: map[string]string{"run": "r-1"}, Author: []string{"agent:bob"}, CreatedBefore: "2026-12-09T00:00:00Z", Note: "done"})
	if err != nil || n != 2 {
		t.Fatalf("CloseMail = %d, %v", n, err)
	}
	wantClose := mail.Match{Kinds: []string{"script.result"}, To: "agent:alice", Data: map[string]string{"run": "r-1"},
		Author: []string{"agent:bob"}, CreatedBefore: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)}
	if len(f.sender.closes) != 1 || !reflect.DeepEqual(f.sender.closes[0], wantClose) || f.sender.notes[0] != "done" {
		t.Fatalf("close = %+v %v; want %+v", f.sender.closes, f.sender.notes, wantClose)
	}
	if _, err := f.client.CloseMail(ctx, modproto.MailCloseRequest{Kinds: []string{"task.question"}, Note: "x"}); err == nil {
		t.Fatal("closing a foreign kind succeeded")
	}

	f.sender.listed = []mail.Letter{{ID: "m-3", Seq: 3, From: "system:scripts", To: "agent:alice", Kind: "script.notice",
		Data: map[string]any{}, CreatedAt: "c", Attempts: 2}}
	letters, err := f.client.Letters(ctx, modproto.MailLettersQuery{To: "agent:alice", Kinds: []string{"script.result", "script.notice"},
		State: "any", IdempotencyKey: "k1", Newest: true, Limit: 5})
	want := []modproto.Letter{{ID: "m-3", Seq: 3, From: "system:scripts", To: "agent:alice", Kind: "script.notice",
		Data: map[string]any{}, CreatedAt: "c"}}
	if err != nil || !reflect.DeepEqual(letters, want) {
		t.Fatalf("Letters = %+v, %v; want %+v", letters, err, want)
	}
	if _, err := f.client.Letters(ctx, modproto.MailLettersQuery{To: "agent:alice", Kinds: []string{"script.result"},
		IdempotencyKey: "script-run:42"}); err != nil {
		t.Fatal(err)
	}
	wantLists := []mail.Match{
		{To: "agent:alice", Kinds: []string{"script.result", "script.notice"}, IdempotencyKey: "plugin:scripts:k1", Newest: true, Limit: 5},
		{To: "agent:alice", Kinds: []string{"script.result"}, IdempotencyKey: "script-run:42", OpenOnly: true, Limit: 100},
	}
	if !reflect.DeepEqual(f.sender.lists, wantLists) {
		t.Fatalf("lists = %+v; want %+v", f.sender.lists, wantLists)
	}
}

// TestSetAILimitsReturnsZeroWithAnError: an answer of PUT ai/limits that
// cannot be read returns 0 changed together with the error, not the part
// of the answer that was read.
func TestSetAILimitsReturnsZeroWithAnError(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(testutil.ShortDir(t), "core.sock")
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
