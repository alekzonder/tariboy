package tasks

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// A separate registry owns the agent lifetimes and holds. The workflow
// fixture keeps local fixture agents only to satisfy the old shared FK.
type selectionReferences struct{ refs *store.AgentReferences }

func (r selectionReferences) AgentReferences(ctx context.Context) (modproto.AgentReferencePage, error) {
	return r.refs.Page(ctx, "tasks", 0, modproto.MaxAgentReferences, "")
}

func (r selectionReferences) PatchAgentReferences(ctx context.Context, p modproto.AgentReferencePatch) (modproto.AgentReferenceResult, error) {
	return r.refs.Patch(ctx, "tasks", p, nil)
}

func selectionFixture(t *testing.T, sticky bool) (svc, registry *Service) {
	t.Helper()
	ctx := t.Context()
	svc, actor := workflowFixture(t)
	st := storetest.Open(t)
	registry = NewService(st.DB, "customer", nil)
	for _, name := range []string{"dev-1", "dev-2", "reviewer-1"} {
		seedAgent(t, registry, name, "")
	}
	enableAgents(t, registry)
	migration, err := os.ReadFile("../migrations/0003_pool_identities.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.db.Exec(string(migration) + `
		CREATE TABLE goal_owner_epoch(singleton INTEGER PRIMARY KEY,generation INTEGER);
		INSERT INTO goal_owner_epoch VALUES (1,0);`); err != nil {
		t.Fatal(err)
	}
	svc.SetReader(svc.db)
	svc.SetAgentSource(moduleapitest.NewCore(t, st, nil, moduleapitest.TasksIdentity()))
	if err := svc.InitPoolReferences(ctx, selectionReferences{store.NewAgentReferences(st)}, selectionOwnerCheck); err != nil {
		t.Fatal(err)
	}
	mustRebindPool(t, svc, actor, "developers", []string{"dev-1", "dev-2"}, 0)
	mustRebindPool(t, svc, actor, "reviewers", []string{"reviewer-1"}, 0)
	def := engineDefinition()
	def.StickyHolder = sticky
	seedEngineImage(t, svc, def)
	if _, err := svc.SetQueueWorkflow(ctx, actor, "DEV", "development:0.1.0", 0); err != nil {
		t.Fatal(err)
	}
	return svc, registry
}

func setDevelopers(t *testing.T, svc *Service, revision int64, names ...string) {
	t.Helper()
	if _, err := svc.RebindAgentPool(t.Context(), operatorOf(svc), "DEV", "developers", names, revision, ""); err != nil {
		t.Fatal(err)
	}
}

// Capture the projection before the last unbind and deliver it after an
// explicit rebind to the replacement. Return the live source for the retry.
func replaceDeveloper(t *testing.T, svc, registry *Service) agentSnapshotSource {
	t.Helper()
	live := svc.agentSource
	views, err := live.Agents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	setDevelopers(t, svc, 1, "dev-2")
	deleteAgent(t, registry, "dev-1")
	seedAgent(t, registry, "dev-1", "")
	enableAgents(t, registry)
	setDevelopers(t, svc, 2, "dev-1", "dev-2")
	svc.SetAgentSource(&fakeAgentSource{agents: views})
	return live
}

func refuseStaleSelection(t *testing.T, svc *Service, task Task, attempt func() error) {
	t.Helper()
	state := func() []any {
		return []any{taskDetail(t, svc, task), workflowView(t, svc, task),
			holderFor(t, svc, task, "developers"), taskEvents(t, svc, task)}
	}
	before := state()
	if err := attempt(); err == nil {
		t.Error("accepted a stale or missing pool identity")
	}
	if !reflect.DeepEqual(before, state()) {
		t.Error("stale selection changed task, waits, visits, holder or events")
	}
}

func TestPoolIdentitySelection(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{dispatchFreeMember, dispatchPreviousHolder, dispatchSticky} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			svc, registry := selectionFixture(t, reason == dispatchSticky)
			actor, ctx := operatorOf(svc), t.Context()
			if reason == dispatchFreeMember {
				setLocalGoalKey(t, svc, "dev-1", "busy")
				setLocalGoalKey(t, svc, "dev-2", "busy")
			}
			task := mustCreateDev(t, svc, actor, "dispatch")
			attempt := func() error {
				_, err := svc.DispatchPending(ctx)
				return err
			}
			if reason == dispatchFreeMember {
				setLocalGoalKey(t, svc, "dev-1", "")
				setAgent(t, registry, "dev-1", "current_goal_task_key = 'busy'")
			} else {
				enter(t, svc, task.Key, "approval", "ask")
				attempt = func() error {
					_, err := svc.Advance(ctx, actor, task.Key, AdvanceInput{Outcome: "rejected"})
					return err
				}
				if reason == dispatchSticky {
					setLocalGoalKey(t, svc, "dev-1", "busy")
				}
			}
			live := replaceDeveloper(t, svc, registry)
			refuseStaleSelection(t, svc, task, attempt)
			svc.SetAgentSource(live)
			if err := attempt(); err != nil {
				t.Fatal(err)
			}
			if got := eventPayload(t, svc, task, "workflow.dispatched"); got["agent"] != "dev-1" || got["reason"] != reason {
				t.Fatalf("fresh dispatch = %v, want dev-1 via %s", got, reason)
			}
		})
	}
	for _, name := range []string{"reassign", "current holder", "missing ID"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, registry := selectionFixture(t, false)
			actor, ctx := operatorOf(svc), t.Context()
			task := mustCreateDev(t, svc, actor, "reassign")
			if name == "reassign" {
				if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-2"); err != nil {
					t.Fatal(err)
				}
				setCounters(t, svc, task)
				if _, err := svc.AddComment(ctx, AgentActor("dev-2"), task.Key, AddCommentInput{Body: "@user:customer which API?"}); err != nil {
					t.Fatal(err)
				}
			}
			live := replaceDeveloper(t, svc, registry)
			if name == "missing ID" {
				svc.SetAgentSource(live)
				if _, err := svc.db.Exec("DELETE FROM pool_member_identities WHERE agent='dev-1'"); err != nil {
					t.Fatal(err)
				}
			}
			refuseStaleSelection(t, svc, task, func() error {
				_, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-1")
				return err
			})
		})
	}
}

func TestPoolIdentityAvailability(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"mark", "pause", "clear"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			svc, registry := selectionFixture(t, false)
			task := mustCreateDev(t, svc, operatorOf(svc), "availability")
			if action != "clear" {
				setAgent(t, registry, "dev-1", "enabled = 0")
			}
			replaceDeveloper(t, svc, registry)
			if action != "mark" {
				forceHolders(t, svc, task, "unavailable_since = ?", svc.now())
			}
			snap, err := svc.engine.snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			refuseStaleSelection(t, svc, task, func() error {
				_, err := svc.checkHolder(t.Context(), snap, task.ID, svc.clock().Add(24*time.Hour))
				return err
			})
		})
	}
}

func TestPoolIdentityLeftPool(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	task := mustCreateDev(t, svc, operatorOf(svc), "availability")
	setDevelopers(t, svc, 1, "dev-2")
	if _, err := svc.CheckHolders(t.Context(), svc.clock()); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.CheckHolders(t.Context(), svc.clock().Add(24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("left pool pauses = %d, %v", n, err)
	}
	if waits := openWaitRows(t, svc, task); len(waits) != 1 || !strings.Contains(waits[0].body, "no longer a member") {
		t.Fatalf("left pool waits = %v", waits)
	}
}
