package modkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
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
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
	client *modkit.Client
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
	f.client = modkit.NewClient(f.socket, tok)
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
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != 404 || modkit.IsUnreachable(err) {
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
	bad := modkit.NewClient(f.socket, "wrong")
	if _, err := bad.Agents(ctx); !errors.As(err, &ce) || ce.Status != 401 {
		t.Fatalf("bad token = %v, want 401", err)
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
	client := modkit.NewClient(serveUnix(t, a), tok)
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
		var conflict *modkit.CoreError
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
	var ce *modkit.CoreError
	if !modkit.IsCursorExpired(err) || !errors.As(err, &ce) || ce.FirstSeq != 3 || modkit.IsUnreachable(err) {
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
	_, err := modkit.NewClient(sock, "t").SendMail(context.Background(), modproto.MailSendRequest{To: "agent:alice"})
	got, ok := modkit.InboxFullLetter(err)
	want := modproto.Letter{ID: "m-9", Seq: 9, From: "system:scripts", To: "agent:alice", Kind: "script.result",
		Data: map[string]any{"run": "r-1"}, NeedsReply: true, CreatedAt: "c", AnsweredAt: "c", DeadAt: "c",
		DeadReason: mail.DeadQueueLimit}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("InboxFullLetter = %+v, %v; want %+v", got, ok, want)
	}
	for _, other := range []error{nil, errors.New("x"), &modkit.CoreError{Status: http.StatusConflict, Code: "handover_restarted"},
		&modkit.CoreError{Status: http.StatusConflict, Code: modproto.CodeInboxFull}} {
		if _, ok := modkit.InboxFullLetter(other); ok {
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
