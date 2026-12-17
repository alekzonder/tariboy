package loop

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// focusFixture is a manager whose agent alice runs iteration alice-1, with a
// real AI proxy token registry behind it.
type focusFixture struct {
	m      *Manager
	tokens *aiproxy.TokenRegistry
	token  string
}

// newFocusFixture builds the fixture; lease mints a live lease for alice-1
// labelled task/epic, and key is the focus key the iteration was prepared
// with.
func newFocusFixture(t *testing.T, lease bool, task, epic, key string) focusFixture {
	t.Helper()
	tokens := aiproxy.NewTokenRegistry(nil)
	m := NewManager(ManagerConfig{Proxy: aiproxy.New(aiproxy.Config{Tokens: tokens})})
	m.runtimes.beginAdoption(agentdir.LiveIteration{Agent: "alice", ID: "alice-1"})
	m.noteIterationGoal("alice", "alice-1", key, time.Now())
	f := focusFixture{m: m, tokens: tokens}
	if lease {
		tok, err := tokens.Mint(aiproxy.Attribution{Agent: "alice", Iteration: "alice-1", TaskID: task, EpicID: epic})
		if err != nil {
			t.Fatal(err)
		}
		f.token = tok
	}
	return f
}

// labels are the task and root labels of the fixture's lease.
func (f focusFixture) labels(t *testing.T) (string, string) {
	t.Helper()
	a, ok := f.tokens.Resolve(f.token)
	if !ok {
		t.Fatal("the lease is gone")
	}
	return a.TaskID, a.EpicID
}

func (f focusFixture) key(t *testing.T) string {
	t.Helper()
	key, ok := f.m.iterationTask("alice", "alice-1")
	if !ok {
		t.Fatal("the focus memory lost the iteration")
	}
	return key
}

func TestSetIterationFocus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name               string
		lease              bool
		task, epic, key    string
		agent, iteration   string
		leases             int
		set                modproto.IterationFocusParts
		wantTask, wantEpic string
		wantKey            string
	}{
		{name: "both empty", lease: true, agent: "alice", iteration: "alice-1",
			leases: 1, set: modproto.IterationFocusParts{Key: true, Labels: true},
			wantTask: "DEV-2", wantEpic: "DEV-1", wantKey: "DEV-2"},
		// SetTaskIfEmpty refuses a lease labelled with another task: the
		// goal_failed of today's /tools/goal/set.
		{name: "other labels", lease: true, task: "DEV-9", epic: "DEV-8", agent: "alice", iteration: "alice-1",
			leases: 0, wantTask: "DEV-9", wantEpic: "DEV-8", wantKey: ""},
		{name: "same labels", lease: true, task: "DEV-2", epic: "DEV-1", agent: "alice", iteration: "alice-1",
			leases: 1, set: modproto.IterationFocusParts{Key: true},
			wantTask: "DEV-2", wantEpic: "DEV-1", wantKey: "DEV-2"},
		// An iteration on a letter task the module could not read: a key,
		// no labels.
		{name: "key already set", lease: true, key: "DEV-5", agent: "alice", iteration: "alice-1",
			leases: 1, set: modproto.IterationFocusParts{Labels: true},
			wantTask: "DEV-2", wantEpic: "DEV-1", wantKey: "DEV-5"},
		{name: "no live lease", agent: "alice", iteration: "alice-1", leases: 0, wantKey: ""},
		{name: "another iteration", lease: true, agent: "alice", iteration: "alice-0", leases: 0, wantKey: ""},
		{name: "another agent", lease: true, agent: "bob", iteration: "alice-1", leases: 0, wantKey: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFocusFixture(t, tc.lease, tc.task, tc.epic, tc.key)
			leases, set := f.m.SetIterationFocus(tc.agent, tc.iteration, "DEV-2", "DEV-2", "DEV-1")
			if leases != tc.leases || set != tc.set {
				t.Fatalf("SetIterationFocus = %d, %+v; want %d, %+v", leases, set, tc.leases, tc.set)
			}
			if tc.lease {
				if task, epic := f.labels(t); task != tc.wantTask || epic != tc.wantEpic {
					t.Fatalf("lease labels = %q, %q; want %q, %q", task, epic, tc.wantTask, tc.wantEpic)
				}
			}
			if key := f.key(t); key != tc.wantKey {
				t.Fatalf("focus key = %q; want %q", key, tc.wantKey)
			}
		})
	}
}

// An iteration the focus memory does not hold (adopted after a restart) gets
// the labels and no key.
func TestSetIterationFocusWithoutMemoryEntry(t *testing.T) {
	t.Parallel()
	f := newFocusFixture(t, true, "", "", "")
	f.m.iterationFinished("alice", "alice-1")
	leases, set := f.m.SetIterationFocus("alice", "alice-1", "DEV-2", "DEV-2", "DEV-1")
	if leases != 1 || set != (modproto.IterationFocusParts{Labels: true}) {
		t.Fatalf("SetIterationFocus = %d, %+v; want 1, labels only", leases, set)
	}
	if _, ok := f.m.iterationTask("alice", "alice-1"); ok {
		t.Fatal("the focus memory gained an entry")
	}
}

// Without a proxy that labels leases nothing is set.
func TestSetIterationFocusWithoutProxy(t *testing.T) {
	t.Parallel()
	m := NewManager(ManagerConfig{})
	m.runtimes.beginAdoption(agentdir.LiveIteration{Agent: "alice", ID: "alice-1"})
	m.noteIterationGoal("alice", "alice-1", "", time.Now())
	leases, set := m.SetIterationFocus("alice", "alice-1", "DEV-2", "DEV-2", "DEV-1")
	if leases != 0 || set != (modproto.IterationFocusParts{}) {
		t.Fatalf("SetIterationFocus = %d, %+v; want nothing", leases, set)
	}
	if key, _ := m.iterationTask("alice", "alice-1"); key != "" {
		t.Fatalf("focus key = %q; want none", key)
	}
}

func TestClearIterationFocus(t *testing.T) {
	t.Parallel()
	both := modproto.IterationFocusParts{Key: true, Labels: true}
	cases := []struct {
		name              string
		iteration         string
		parts, want       modproto.IterationFocusParts
		wantTask, wantKey string
	}{
		{name: "both", iteration: "alice-1", parts: both, want: both},
		{name: "labels only", iteration: "alice-1", parts: modproto.IterationFocusParts{Labels: true},
			want: modproto.IterationFocusParts{Labels: true}, wantKey: "DEV-2"},
		{name: "key only", iteration: "alice-1", parts: modproto.IterationFocusParts{Key: true},
			want: modproto.IterationFocusParts{Key: true}, wantTask: "DEV-2"},
		{name: "another iteration", iteration: "alice-0", parts: both, wantTask: "DEV-2", wantKey: "DEV-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFocusFixture(t, true, "", "", "")
			if leases, set := f.m.SetIterationFocus("alice", "alice-1", "DEV-2", "DEV-2", "DEV-1"); leases != 1 || set != both {
				t.Fatalf("SetIterationFocus = %d, %+v; want both set", leases, set)
			}
			if got := f.m.ClearIterationFocus("alice", tc.iteration, tc.parts); got != tc.want {
				t.Fatalf("ClearIterationFocus = %+v; want %+v", got, tc.want)
			}
			if task, _ := f.labels(t); task != tc.wantTask {
				t.Fatalf("lease task = %q; want %q", task, tc.wantTask)
			}
			if key := f.key(t); key != tc.wantKey {
				t.Fatalf("focus key = %q; want %q", key, tc.wantKey)
			}
		})
	}
}
