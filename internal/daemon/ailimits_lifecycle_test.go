package daemon

import (
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/ailimits"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// aiLimitOwners opens the daemon's database and lists the modules that hold
// AI limits.
func aiLimitOwners(t *testing.T, db string) []string {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	owners, err := ailimits.New(st).Owners()
	if err != nil {
		t.Fatal(err)
	}
	return owners
}

// seedAILimits gives the gone module ghost (no record), the disabled
// installed module parked and the installed module Tasks one AI limit each.
// The task BUD-a has a budget, so tasks, which replaces its whole set with
// the limits of its budgets when it starts, holds a limit after the start.
func seedAILimits(t *testing.T, base string) {
	t.Helper()
	startTasksDaemon(t, base, Options{}).stop()
	db := paths.New(base).DB()
	private := openTasksDB(t, base)
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := plugins.NewStore(st, time.Now).Upsert(plugins.Record{Name: "parked", Version: "1.0.0",
		ProtocolVersion: 2, Exec: "run.sh", Enabled: false, State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO task_queues(prefix, name, created_at, updated_at)
			VALUES ('BUD', 'Budgets', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO tasks(task_key, queue_prefix, title, status, author, customer, budget_usd, created_at, updated_at)
			VALUES ('BUD-a', 'BUD', 'budgeted', 'open', 'user:customer', 'user:customer', 1,
			'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
	} {
		if _, err := private.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	limits := ailimits.New(st)
	for _, module := range []string{"ghost", "parked", "tasks"} {
		if _, err := limits.Replace(module, []modproto.AILimit{{ID: "a", Label: "task_id", Values: []string{"A"},
			LimitUSD: 1, Message: "spent", Scope: "task A"}}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAILimitsFollowModuleLifecycle: at start the daemon drops the AI limits
// of a module that is gone and keeps those of a disabled installed module and
// of the installed Tasks module; plugin rm then drops the removed module's limits. It
// does so with modules off too.
func TestAILimitsFollowModuleLifecycle(t *testing.T) {
	t.Parallel()
	for _, modules := range []string{"", "off"} {
		t.Run("modules="+modules, func(t *testing.T) {
			t.Parallel()
			base := newModuleBase(t)
			p := paths.New(base)
			seedAILimits(t, base)
			d := startModuleDaemon(t, base, tasksModuleBinaries(t), Options{Modules: modules})
			if _, err := d.cl.Call("DELETE", "/api/plugins/parked", nil); err != nil {
				t.Fatalf("plugin rm parked: %v", err)
			}
			d.stop()
			if owners := aiLimitOwners(t, p.DB()); !reflect.DeepEqual(owners, []string{"tasks"}) {
				t.Fatalf("AI limit owners = %v; want tasks only", owners)
			}
		})
	}
}

// TestAILimitsSweptAtStartKeepDisabled: the start sweep alone keeps the
// limits of the disabled module.
func TestAILimitsSweptAtStartKeepDisabled(t *testing.T) {
	t.Parallel()
	base := newModuleBase(t)
	p := paths.New(base)
	seedAILimits(t, base)
	d := startModuleDaemon(t, base, tasksModuleBinaries(t), Options{})
	d.stop()
	if owners := aiLimitOwners(t, p.DB()); !reflect.DeepEqual(owners, []string{"parked", "tasks"}) {
		t.Fatalf("AI limit owners = %v; want parked, tasks", owners)
	}
}
