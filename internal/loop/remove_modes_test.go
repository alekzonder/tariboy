package loop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/agentdir"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// removeFixture runs one agent with durable history: CONTEXT.md, audit.jsonl,
// an iteration directory and row with a tag, and the seeded side-table rows.
func removeFixture(t *testing.T, name string) (*Manager, *agent.Store, agentdir.Layout, *store.Store) {
	t.Helper()
	r := &fakeRunner{outcomes: []Outcome{{Status: "done", DoneFlag: true}}}
	m, as, agentsDir, s := newManager(t, r)
	t.Cleanup(m.Shutdown)
	if _, err := m.Run(registry.RunSpec{ImageRef: "basic:latest", Name: name,
		Harness: "stub", Plugins: []string{"context"}}); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(agentsDir, name)
	mustWrite(t, l.ContextPath(), "remember me")
	mustWrite(t, l.AuditLog(), "{\"type\":\"status\"}\n")
	if err := os.MkdirAll(l.IterationDir("iter-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := as.CreateIteration(agent.Iteration{ID: "iter-1", Agent: name,
		Trigger: "manual", Status: "done", StartedAt: "2026-07-13T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := as.MutateIterationTags(name, agent.TagOpAdd, []string{"iter-1"}, []string{"good"}); err != nil {
		t.Fatal(err)
	}
	seedLeakedRows(t, s, name)
	return m, as, l, s
}

func countRows(t *testing.T, s *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// TestRemoveDefaultDeletesAgentKeepsHistory is the defect: a plain remove
// must delete the agent row, and keep iterations, their tags, ai_requests,
// CONTEXT.md, audit.jsonl and the iteration directory.
func TestRemoveDefaultDeletesAgentKeepsHistory(t *testing.T) {
	t.Parallel()
	m, as, l, s := removeFixture(t, "gone")

	if err := m.Remove("gone", true, store.RemoveModeRemove); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if ok, _ := as.Exists("gone"); ok {
		t.Fatal("remove kept the agents row")
	}
	if its, _ := as.ListIterations("gone"); len(its) != 1 {
		t.Fatalf("remove dropped iteration rows: got %d, want 1", len(its))
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM iteration_tags WHERE iteration_id = 'iter-1'`); n != 1 {
		t.Fatalf("remove dropped iteration tags: %d", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM ai_requests WHERE agent = 'gone'`); n != 1 {
		t.Fatalf("remove dropped ai_requests: %d", n)
	}
	for _, p := range []string{l.ContextPath(), l.AuditLog(), l.IterationDir("iter-1")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("remove dropped %s: %v", p, err)
		}
	}
	for _, d := range []string{l.ImageDir(), l.BinDir(), l.Workdir()} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("remove kept rebuildable dir %s (err=%v)", d, err)
		}
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM schedules WHERE agent = 'gone'`,
		`SELECT COUNT(*) FROM scripts WHERE agent = 'gone'`,
		`SELECT COUNT(*) FROM script_result_outbox WHERE agent = 'gone'`,
		`SELECT COUNT(*) FROM retention_policies WHERE agent = 'gone'`,
		`SELECT COUNT(*) FROM budgets WHERE scope = 'agent:gone'`,
		`SELECT COUNT(*) FROM mail WHERE recipient = 'agent:gone'`,
	} {
		if n := countRows(t, s, q); n != 0 {
			t.Fatalf("%s = %d after remove, want 0", q, n)
		}
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM mail WHERE id = 'm-sent'`); n != 1 {
		t.Fatalf("remove deleted the letter the agent sent: %d", n)
	}
	if st, err := m.LiveState("gone"); err == nil {
		t.Fatalf("LiveState after remove = %q, want an error", st)
	}
}

// TestRemoveKeepLeavesStoppedRow is the compose down mode: the row stays
// stopped with all history, only the rebuildable tree goes.
func TestRemoveKeepLeavesStoppedRow(t *testing.T) {
	t.Parallel()
	m, as, l, s := removeFixture(t, "kept")
	before := leakedRowCount(t, s, "kept")

	if err := m.Remove("kept", true, store.RemoveModeKeep); err != nil {
		t.Fatalf("keep remove: %v", err)
	}
	got, err := as.Get("kept")
	if err != nil || got.Enabled {
		t.Fatalf("keep remove row = %+v, %v; want a stopped row", got, err)
	}
	if n := leakedRowCount(t, s, "kept"); n != before {
		t.Fatalf("keep remove changed side-table rows: %d, want %d", n, before)
	}
	if _, err := os.Stat(l.ContextPath()); err != nil {
		t.Fatalf("keep remove dropped CONTEXT.md: %v", err)
	}
	if _, err := os.Stat(l.ImageDir()); !os.IsNotExist(err) {
		t.Fatalf("keep remove kept the image tree (err=%v)", err)
	}
}

// TestRemoveWritesAgentRemovedEventPerMode: the three modes each append one
// agent.removed event carrying the mode, in the transaction of the change.
func TestRemoveWritesAgentRemovedEventPerMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []store.RemoveMode{store.RemoveModeRemove, store.RemoveModeKeep, store.RemoveModePurge} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			m, _, _, s := removeFixture(t, "ev")
			if err := m.Remove("ev", true, mode); err != nil {
				t.Fatalf("remove: %v", err)
			}
			var data string
			err := s.DB.QueryRow(`SELECT data FROM module_events WHERE type='agent.removed' AND agent='ev'`).Scan(&data)
			if err != nil || !strings.Contains(data, `"mode":"`+string(mode)+`"`) {
				t.Fatalf("agent.removed data = %q, %v", data, err)
			}
			if n := countRows(t, s, `SELECT COUNT(*) FROM module_events WHERE type='agent.removed'`); n != 1 {
				t.Fatalf("agent.removed events = %d, want 1", n)
			}
		})
	}
}

// TestRemoveDefaultDeletesRowLeftByOldVersion covers an agent that an older
// version "removed": the row is stopped and the image tree is gone.
func TestRemoveDefaultDeletesRowLeftByOldVersion(t *testing.T) {
	t.Parallel()
	m, as, l, _ := removeFixture(t, "legacy")
	if err := m.Remove("legacy", true, store.RemoveModeKeep); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("legacy", true, store.RemoveModeRemove); err != nil {
		t.Fatalf("second remove: %v", err)
	}
	if ok, _ := as.Exists("legacy"); ok {
		t.Fatal("second remove kept the agents row")
	}
	if _, err := os.Stat(l.ContextPath()); err != nil {
		t.Fatalf("second remove dropped CONTEXT.md: %v", err)
	}
}

// TestRemoveDefaultRejectsPoolMemberBeforeStopping proves the plain remove
// checks pool membership before it touches the agent. The check now arrives
// through ManagerConfig.RemoveCheck, which the daemon wires to the module
// hooks; the fake below answers as the tasks checker does for a pool member.
func TestRemoveDefaultRejectsPoolMemberBeforeStopping(t *testing.T) {
	t.Parallel()
	m, as, l, s := removeFixture(t, "pooled")
	if err := m.Start("pooled"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DAO','DAO','t','t')`,
		`INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at) VALUES (1,'DAO','developers','t','t')`,
		`INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'pooled',0)`,
	} {
		if _, err := s.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	m.cfg.RemoveCheck = func(_ context.Context, agentName, mode string) (modproto.AgentRemoveCheckResponse, error) {
		if agentName != "pooled" || mode != "remove" {
			t.Errorf("RemoveCheck got %q/%q, want pooled/remove", agentName, mode)
		}
		return modproto.AgentRemoveCheckResponse{Allow: false,
			Message: "agent pooled is a member of agent pool developers in queue DAO; remove it from the pool in the queue settings, then delete the agent"}, nil
	}

	err := m.Remove("pooled", true, store.RemoveModeRemove)
	if err == nil || !strings.Contains(err.Error(), "agent pool developers in queue DAO") {
		t.Fatalf("remove of a pool member = %v, want a pool error", err)
	}
	if got, _ := as.Get("pooled"); !got.Enabled {
		t.Fatal("rejected remove stopped the agent")
	}
	if _, err := os.Stat(l.Workdir()); err != nil {
		t.Fatalf("rejected remove dropped the workdir: %v", err)
	}
	if m.runtimes.runtime("pooled") == nil {
		t.Fatal("rejected remove tore down the runtime")
	}
}

// removeCheckFunc is a recording RemoveCheck.
type removeCheckFunc struct {
	calls []string
	fn    func(agent, mode string) (modproto.AgentRemoveCheckResponse, error)
}

func (r *removeCheckFunc) check(_ context.Context, agent, mode string) (modproto.AgentRemoveCheckResponse, error) {
	r.calls = append(r.calls, agent+"/"+mode)
	return r.fn(agent, mode)
}

// TestRemoveCheckMatrix proves the Manager calls the removal check for remove
// and purge (after the agent read, before any teardown), never for keep,
// surfaces a down provider's 503 unchanged, leaves a refused agent intact,
// and makes no call on the purge-leftovers path.
func TestRemoveCheckMatrix(t *testing.T) {
	t.Parallel()

	t.Run("refusal keeps the agent running", func(t *testing.T) {
		t.Parallel()
		m, as, l, _ := removeFixture(t, "held")
		if err := m.Start("held"); err != nil {
			t.Fatal(err)
		}
		check := &removeCheckFunc{fn: func(_, _ string) (modproto.AgentRemoveCheckResponse, error) {
			return modproto.AgentRemoveCheckResponse{Allow: false, Message: "held back"}, nil
		}}
		m.cfg.RemoveCheck = check.check
		for _, mode := range []store.RemoveMode{store.RemoveModeRemove, store.RemoveModePurge} {
			err := m.Remove("held", true, mode)
			if err == nil || err.Error() != "held back" {
				t.Fatalf("%s: error = %v, want held back", mode, err)
			}
		}
		if want := []string{"held/remove", "held/purge"}; len(check.calls) != 2 || check.calls[0] != want[0] || check.calls[1] != want[1] {
			t.Fatalf("calls = %v, want %v", check.calls, want)
		}
		if got, _ := as.Get("held"); !got.Enabled {
			t.Fatal("refused remove stopped the agent")
		}
		if _, err := os.Stat(l.Workdir()); err != nil {
			t.Fatalf("refused remove dropped the workdir: %v", err)
		}
		if m.runtimes.runtime("held") == nil {
			t.Fatal("refused remove tore down the runtime")
		}
	})

	t.Run("down provider error passes through", func(t *testing.T) {
		t.Parallel()
		m, as, l, _ := removeFixture(t, "downed")
		if err := m.Start("downed"); err != nil {
			t.Fatal(err)
		}
		down := api.UserError{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable,
			Msg: "module tasks is unavailable"}
		m.cfg.RemoveCheck = func(context.Context, string, string) (modproto.AgentRemoveCheckResponse, error) {
			return modproto.AgentRemoveCheckResponse{}, down
		}
		err := m.Remove("downed", true, store.RemoveModeRemove)
		var ue api.UserError
		if !errors.As(err, &ue) || ue.Code != down.Code || ue.Status != down.Status || ue.Msg != down.Msg {
			t.Fatalf("remove = %#v, want the down UserError unchanged", err)
		}
		if got, _ := as.Get("downed"); !got.Enabled {
			t.Fatal("remove with a down provider stopped the agent")
		}
		if _, err := os.Stat(l.Workdir()); err != nil {
			t.Fatalf("remove with a down provider dropped the workdir: %v", err)
		}
	})

	t.Run("keep makes no call", func(t *testing.T) {
		t.Parallel()
		m, _, _, _ := removeFixture(t, "kept2")
		check := &removeCheckFunc{fn: func(_, _ string) (modproto.AgentRemoveCheckResponse, error) {
			return modproto.AgentRemoveCheckResponse{Allow: false, Message: "held back"}, nil
		}}
		m.cfg.RemoveCheck = check.check
		if err := m.Remove("kept2", true, store.RemoveModeKeep); err != nil {
			t.Fatalf("keep remove: %v", err)
		}
		if len(check.calls) != 0 {
			t.Fatalf("keep called the hook: %v", check.calls)
		}
	})

	t.Run("purge leftovers makes no call", func(t *testing.T) {
		t.Parallel()
		m, _, l, _ := removeFixture(t, "rest2")
		allow := &removeCheckFunc{fn: func(_, _ string) (modproto.AgentRemoveCheckResponse, error) {
			return modproto.AgentRemoveCheckResponse{Allow: true}, nil
		}}
		m.cfg.RemoveCheck = allow.check
		if err := m.Remove("rest2", true, store.RemoveModeRemove); err != nil {
			t.Fatal(err)
		}
		// From here the check would refuse; the leftovers path must not ask.
		refuse := &removeCheckFunc{fn: func(_, _ string) (modproto.AgentRemoveCheckResponse, error) {
			return modproto.AgentRemoveCheckResponse{Allow: false, Message: "held back"}, nil
		}}
		m.cfg.RemoveCheck = refuse.check
		if err := m.Remove("rest2", true, store.RemoveModePurge); err != nil {
			t.Fatalf("purge of leftovers: %v", err)
		}
		if len(refuse.calls) != 0 {
			t.Fatalf("purge leftovers called the hook: %v", refuse.calls)
		}
		if _, err := os.Stat(l.Root); !os.IsNotExist(err) {
			t.Fatalf("purge kept the agent directory (err=%v)", err)
		}
		// Nothing left: the old not-found error, still no call.
		err := m.Remove("rest2", true, store.RemoveModePurge)
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("purge with nothing left = %v, want not found", err)
		}
		if len(refuse.calls) != 0 {
			t.Fatalf("empty purge called the hook: %v", refuse.calls)
		}
	})
}

// TestRemovePurgeDeletesLeftoversOfRemovedAgent proves --purge still deletes
// the history a plain remove kept, although the agents row is gone.
func TestRemovePurgeDeletesLeftoversOfRemovedAgent(t *testing.T) {
	t.Parallel()
	m, as, l, s := removeFixture(t, "rest")
	if err := m.Remove("rest", true, store.RemoveModeRemove); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("rest", true, store.RemoveModePurge); err != nil {
		t.Fatalf("purge of leftovers: %v", err)
	}
	if its, _ := as.ListIterations("rest"); len(its) != 0 {
		t.Fatalf("purge kept iteration rows: %d", len(its))
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM ai_requests WHERE agent = 'rest'`); n != 0 {
		t.Fatalf("purge kept ai_requests: %d", n)
	}
	if _, err := os.Stat(l.Root); !os.IsNotExist(err) {
		t.Fatalf("purge kept the agent directory (err=%v)", err)
	}
	if err := m.Remove("rest", true, store.RemoveModePurge); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("purge with nothing left = %v, want not found", err)
	}
}

// TestRunAfterRemoveReusesHistory proves an agent created under the name of a
// removed one starts and inherits the kept history.
func TestRunAfterRemoveReusesHistory(t *testing.T) {
	t.Parallel()
	m, as, l, _ := removeFixture(t, "again")
	if err := m.Remove("again", true, store.RemoveModeRemove); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(registry.RunSpec{ImageRef: "basic:latest", Name: "again",
		Harness: "stub", Plugins: []string{"context"}}); err != nil {
		t.Fatalf("run after remove: %v", err)
	}
	if ok, _ := as.Exists("again"); !ok {
		t.Fatal("run after remove did not create the agent")
	}
	if b, err := os.ReadFile(l.ContextPath()); err != nil || string(b) != "remember me" {
		t.Fatalf("CONTEXT.md after run = %q, %v; want the kept one", b, err)
	}
	if its, _ := as.ListIterations("again"); len(its) != 1 {
		t.Fatalf("iterations after run = %d, want the kept one", len(its))
	}
}

func TestAgentReferenceRemoveRace(t *testing.T) {
	t.Parallel()
	for _, mode := range []store.RemoveMode{store.RemoveModeRemove, store.RemoveModePurge} {
		t.Run(string(mode), func(t *testing.T) {
			m, as, l, s := removeFixture(t, "held")
			refs := store.NewAgentReferences(s)
			m.cfg.References = refs
			// Keep the seeded open letter from starting an unrelated iteration.
			m.cfg.Mail = nil
			if err := m.Start("held"); err != nil {
				t.Fatal(err)
			}
			rt := m.runtimes.runtime("held")
			if rt == nil {
				t.Fatal("no runtime")
			}
			l = l.WithRuntime(m.cfg.RuntimeDir)
			ln, err := net.Listen("unix", l.ShimSock())
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			ag, err := as.Get("held")
			if err != nil {
				t.Fatal(err)
			}
			pair := modproto.AgentReference{Name: "held", Incarnation: ag.ModuleView().Incarnation}
			hold := modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{pair}, Release: []modproto.AgentReference{}}
			if _, err := refs.Patch(t.Context(), "owner", hold, nil); err != nil {
				t.Fatal(err)
			}
			before := leakedRowCount(t, s, "held")
			events := countRows(t, s, `SELECT count(*) FROM module_events`)
			err = m.Remove("held", true, mode)
			if err == nil || err.Error() != "agent held is referenced by module owner" {
				t.Errorf("remove: %v", err)
			}
			if got, err := as.Get("held"); err != nil || !got.Enabled || got.ModuleView().Incarnation != pair.Incarnation || m.runtimes.runtime("held") != rt {
				t.Errorf("agent or runtime changed: %v", err)
			}
			for _, p := range []string{l.Sock(), l.ShimSock(), l.ContextPath(), l.Workdir(), l.ImageDir(), l.BinDir(), l.AuditLog(), l.IterationDir("iter-1")} {
				if _, err := os.Stat(p); err != nil {
					t.Error(err)
				}
			}
			if leakedRowCount(t, s, "held") != before || countRows(t, s, `SELECT count(*) FROM module_events`) != events ||
				countRows(t, s, `SELECT count(*) FROM iterations JOIN iteration_tags ON iterations.id = iteration_tags.iteration_id`) != 1 || refs.Removing("held") {
				t.Fatal("rejected removal changed rows or leaked marker")
			}
		})
	}
}

// The initial agent read can itself need the writer. Take the writer only
// once the hook runs, then keep it until the final owner check is waiting.
func TestAgentReferenceRemoveWriterBarrier(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"rollback", "commit"} {
		t.Run(outcome, func(t *testing.T) {
			commit := outcome == "commit"
			m, _, l, s := removeFixture(t, "held")
			refs := store.NewAgentReferences(s)
			m.cfg.References = refs
			l = l.WithRuntime(m.cfg.RuntimeDir)
			ln, err := net.Listen("unix", l.ShimSock())
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			hook := make(chan struct{})
			allow := make(chan struct{})
			m.cfg.RemoveCheck = func(context.Context, string, string) (modproto.AgentRemoveCheckResponse, error) {
				close(hook)
				<-allow
				return modproto.AgentRemoveCheckResponse{Allow: true}, nil
			}
			done := make(chan error, 1)
			go func() { done <- m.Remove("held", true, store.RemoveModeRemove) }()
			select {
			case <-hook:
			case err := <-done:
				t.Fatalf("no hook: %v", err)
			}
			if !refs.Removing("held") || refs.Removing("other") {
				t.Error("missing or mis-scoped marker")
			}
			tx, err := s.DB.Begin()
			if err != nil {
				close(allow)
				t.Fatal(err)
			}
			defer tx.Rollback()
			// Stand in for an admitted writer, bypassing the now-set marker.
			if _, err := tx.Exec(`INSERT INTO module_agent_references VALUES ('owner','held');
				INSERT INTO module_agent_reference_versions VALUES ('owner',lower(hex(randomblob(16))))`); err != nil {
				close(allow)
				t.Fatal(err)
			}
			before := s.DB.Stats().WaitCount
			close(allow)
			if !testutil.WaitFor(5*time.Second, func() bool { return s.DB.Stats().WaitCount > before }) {
				t.Fatal("remove did not wait for writer")
			}
			if _, err := os.Stat(l.ShimSock()); err != nil || !refs.Removing("held") {
				t.Errorf("teardown before commit or marker cleared: %v", err)
			}
			if commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			err = <-done
			if commit && (err == nil || err.Error() != "agent held is referenced by module owner") || !commit && err != nil || refs.Removing("held") {
				t.Fatalf("commit=%v, remove=%v, marked=%v", commit, err, refs.Removing("held"))
			}
		})
	}
}

func TestAgentReferenceRemoveGate(t *testing.T) {
	t.Parallel()
	m, _, l, s := removeFixture(t, "held")
	refs := store.NewAgentReferences(s)
	m.cfg.References = refs
	release, err := m.runtimes.lockAgent(t.Context(), "held")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.runtimes.setBase(ctx, cancel)
	done := make(chan error, 1)
	go func() { done <- m.Remove("held", true, store.RemoveModeRemove) }()
	if !testutil.WaitFor(5*time.Second, func() bool { return refs.Removing("held") }) {
		t.Fatal("agent gate acquired before marker")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || refs.Removing("held") {
		t.Fatalf("gate cancellation: %v", err)
	}
	release()
	m.runtimes.setBase(t.Context(), nil)
	if _, err := s.DB.Exec(`DROP TABLE module_agent_references`); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("held", true, store.RemoveModeRemove); err == nil || refs.Removing("held") {
		t.Fatalf("failed owner read: %v", err)
	}
	if _, err := os.Stat(l.Workdir()); err != nil {
		t.Fatal(err)
	}
	m.cfg.RemoveCheck = func(context.Context, string, string) (modproto.AgentRemoveCheckResponse, error) {
		t.Fatal("unexpected hook")
		return modproto.AgentRemoveCheckResponse{}, nil
	}
	if err := m.Remove("held", true, store.RemoveModeKeep); err != nil || refs.Removing("held") {
		t.Fatalf("keep: %v", err)
	}
	if err := m.cfg.Store.Remove("held"); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("held", true, store.RemoveModePurge); err != nil || refs.Removing("held") {
		t.Fatalf("leftovers: %v", err)
	}
}

// Pause a real PATCH on the writer before it checks the marker. In the first
// order the manager can be waiting in Store.Get. In the second it already
// received the hook's allowance and must wait in FirstOwner.
func TestAgentReferenceRemoveQueuedHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode store.RemoveMode
		when string
	}{
		{store.RemoveModeRemove, "before marker"},
		{store.RemoveModeRemove, "after allowance"},
		{store.RemoveModePurge, "before marker"},
		{store.RemoveModePurge, "after allowance"},
	} {
		t.Run(string(tc.mode)+"/"+tc.when, func(t *testing.T) {
			m, as, _, s := removeFixture(t, "held")
			refs := store.NewAgentReferences(s)
			m.cfg.References = refs
			ag, err := as.Get("held")
			if err != nil {
				t.Fatal(err)
			}
			pair := modproto.AgentReference{Name: "held", Incarnation: ag.ModuleView().Incarnation}
			hold := modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{pair}, Release: []modproto.AgentReference{}}
			admitted, resume := make(chan struct{}), make(chan struct{})
			patch := make(chan error, 1)
			begin := func() error {
				go func() {
					_, err := refs.Patch(t.Context(), "owner", hold, func() error {
						close(admitted)
						<-resume
						return nil
					})
					patch <- err
				}()
				select {
				case <-admitted:
					return nil
				case err := <-patch:
					return fmt.Errorf("PATCH returned before admission: %v", err)
				}
			}
			if tc.when == "before marker" {
				if err := begin(); err != nil {
					t.Fatal(err)
				}
			} else {
				m.cfg.RemoveCheck = func(context.Context, string, string) (modproto.AgentRemoveCheckResponse, error) {
					err := begin()
					return modproto.AgentRemoveCheckResponse{Allow: err == nil}, err
				}
			}
			before := s.DB.Stats().WaitCount
			done := make(chan error, 1)
			go func() { done <- m.Remove("held", true, tc.mode) }()
			select {
			case <-admitted:
			case err := <-done:
				close(resume)
				t.Fatalf("remove returned before waiting for writer: %v", err)
			}
			if !testutil.WaitFor(5*time.Second, func() bool { return refs.Removing("held") && s.DB.Stats().WaitCount > before }) {
				t.Error("manager did not wait for writer under marker")
			}
			close(resume)
			if err := <-patch; !errors.Is(err, store.ErrAgentRemoving) {
				t.Errorf("hold = %v", err)
			}
			if err := <-done; err != nil || refs.Removing("held") {
				t.Fatalf("remove = %v", err)
			}
		})
	}
}
