package loop

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestAutomaticIteration(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"tie", "nearer", "cancel", "revoke", "replace", "pause", "busy", "manual", "provider", "during activation"} {
		t.Run(tc, func(t *testing.T) {
			var r IterationRunner = &fakeRunner{outcomes: []Outcome{{Status: "done", DoneFlag: true}}}
			if tc == "busy" {
				r = &blockingRunner{}
			}
			e, as := newEngine(t, baseAgent(), r)
			now := e.clock()
			e.clock = func() time.Time { return now }
			m := NewManager(ManagerConfig{Store: as, Clock: e.clock})
			e.automatic = &m.runtimes.locksFor("smoke").automatic
			if d, key, ok := e.nextTimer(); !ok || d != 0 || key.request != nil {
				t.Fatal("missing initial interval")
			}
			e.lastRun = now
			life := make(chan struct{})
			delay := time.Minute
			if tc == "nearer" {
				delay = time.Second
			}
			req := modproto.AutomaticIterationRequest{Agent: "smoke", Incarnation: e.incarnation, Revision: "r1", Occurrence: "one", At: store.FormatTime(now.Add(delay))}
			call := func(action, want string) {
				t.Helper()
				req.Action = action
				req.Sequence++
				got, err := m.AutomaticIteration(req, store.ModuleEffect{Publisher: "scheduler", Effect: "iteration", Incarnation: e.incarnation, Occurrence: req.Occurrence, Digest: req.Revision}, life, func() bool { return true })
				if err != nil || got != want {
					t.Fatalf("%s got %s, %v want %s", action, got, err, want)
				}
			}
			call("arm", "armed")
			d, key, ok := e.nextTimer()
			if !ok || d != delay || key.request == nil {
				t.Fatalf("timer %v %v %v", d, key, ok)
			}
			switch tc {
			case "cancel":
				call("cancel", "missed")
			case "revoke":
				close(life)
			case "provider":
				close(life)
				life = make(chan struct{})
				req.Sequence = 0
				call("arm", "armed")
			case "replace":
				if err := as.Delete("smoke"); err != nil {
					t.Fatal(err)
				}
				if err := as.Create(baseAgent()); err != nil {
					t.Fatal(err)
				}
			case "pause":
				if err := as.SetError("smoke", "paused"); err != nil {
					t.Fatal(err)
				}
			case "during activation":
				e.beforeLaunch = func(*agent.Agent) (activatedImage, error) { close(life); return activatedImage{}, nil }
			case "manual":
				key.disarm()
				e.runOnce(t.Context(), TriggerManual, "")
				now = now.Add(delay)
				call("status", "missed")
				if got := iterationTriggers(as); len(got) != 1 || got[0] != "manual" {
					t.Fatal(got)
				}
				return
			}
			now = now.Add(delay)
			e.timerFired(t.Context(), key)
			got := iterationTriggers(as)
			if tc == "nearer" || tc == "tie" {
				if len(got) != 1 || got[0] != "schedule" {
					t.Fatal(got)
				}
				call("status", "started")
				call("arm", "started")
			} else if len(got) != 0 {
				t.Fatal(got)
			}
			if tc == "busy" || tc == "pause" {
				call("status", "missed")
			}
		})
	}
}

func TestAutomaticIterationRefresh(t *testing.T) {
	ag := baseAgent()
	ag.IntervalS = 0
	e, as := newEngine(t, ag, &fakeRunner{})
	m := NewManager(ManagerConfig{Store: as, Clock: e.clock})
	e.automatic = &m.runtimes.locksFor(ag.Name).automatic
	m.runtimes.install(ag.Name, &runtime{engine: e})
	f := &fakeTimerFactory{}
	e.newTimer = f.newTimer
	idle := trackIdle(e)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	idle.wait(t, 1)
	life := make(chan struct{})
	var sequence uint64
	call := func(action, key, want string, delay time.Duration) {
		sequence++
		t.Helper()
		req := modproto.AutomaticIterationRequest{Agent: ag.Name, Incarnation: e.incarnation, Revision: key, Occurrence: key, At: store.FormatTime(e.clock().Add(delay)), Action: action, Sequence: sequence}
		got, err := m.AutomaticIteration(req, store.ModuleEffect{Publisher: "scheduler", Effect: "iteration", Incarnation: e.incarnation, Occurrence: key, Digest: key}, life, func() bool { return true })
		if err != nil || got != want {
			t.Fatalf("%s got %s, %v want %s", action, got, err, want)
		}
	}
	call("arm", "first", "armed", time.Minute)
	idle.wait(t, 1)
	call("arm", "second", "armed", time.Hour)
	idle.wait(t, 1)
	call("cancel", "first", "missed", time.Minute)
	call("status", "second", "armed", time.Hour)
	if f.createdCount() != 2 || f.lastDelay() != time.Hour {
		t.Fatal("timer not replaced")
	}
	close(life)
	idle.wait(t, 1)
	if f.createdCount() != 2 || atomic.LoadInt32(&f.lastTimer().stopped) == 0 {
		t.Fatal("revocation left a timer")
	}
}

func TestAutomaticIterationOutOfOrder(t *testing.T) {
	for _, action := range []string{"status", "cancel", "arm"} {
		t.Run(action, func(t *testing.T) {
			ag := baseAgent()
			ag.IntervalS = 0
			e, as := newEngine(t, ag, &fakeRunner{})
			m := NewManager(ManagerConfig{Store: as, Clock: e.clock})
			e.automatic = &m.runtimes.locksFor(ag.Name).automatic
			life := make(chan struct{})
			first := modproto.AutomaticIterationRequest{Agent: ag.Name, Incarnation: e.incarnation, Revision: "r1", Occurrence: "one", At: store.FormatTime(e.clock().Add(time.Minute)), Action: "arm", Sequence: 1}
			call := func(req modproto.AutomaticIterationRequest) error {
				_, err := m.AutomaticIteration(req, store.ModuleEffect{Publisher: "scheduler", Effect: "iteration", Incarnation: e.incarnation, Occurrence: req.Occurrence, Digest: req.Revision}, life, func() bool { return true })
				return err
			}
			later := first
			later.Action, later.Sequence = action, 2
			if action == "arm" {
				later.Revision, later.Occurrence = "r2", "two"
			}
			if err := call(later); err != nil {
				t.Fatal(err)
			}
			if err := call(first); err == nil {
				t.Fatal("late request accepted")
			}
			_, key, armed := e.nextTimer()
			if action == "arm" {
				if !armed || key.request.effect.Occurrence != "two" {
					t.Fatal("newer timer replaced")
				}
			} else if armed {
				t.Fatal("late request armed")
			}
		})
	}
}
