package loop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/shim"
)

// stubIterationStore is the injectable slice of the agent store used by
// terminal-status finalization. It records the on-disk state of the shim socket
// at the moment the status is committed, which is what pins the removal order.
type stubIterationStore struct {
	it        agent.Iteration
	owner     string
	sockPath  string
	updateErr error
	beforeCAS func()

	updates       int
	sockAtCommit  bool
	attemptedStat string
	committedStat string
}

func (s *stubIterationStore) GetIteration(agentName, id string) (agent.Iteration, error) {
	if s.it.Agent != agentName || s.it.ID != id {
		return agent.Iteration{}, errors.New("no such iteration")
	}
	return s.it, nil
}

func (s *stubIterationStore) FinalizeRunningIteration(it agent.Iteration, _ agent.IterationEnd, owner string) (bool, error) {
	s.updates++
	_, err := os.Stat(s.sockPath)
	s.sockAtCommit = err == nil
	s.attemptedStat = string(it.Status)
	if s.beforeCAS != nil {
		s.beforeCAS()
	}
	if s.updateErr != nil {
		return false, s.updateErr
	}
	if owner != s.owner || s.it.Status != "running" {
		return false, nil
	}
	s.it = it
	s.committedStat = string(it.Status)
	return true, nil
}

// finalizeFixture wires a manager whose finalization store is the stub, plus a
// layout with a shim socket marker on disk for one running iteration.
func finalizeFixture(t *testing.T, updateErr error) (*Manager, *stubIterationStore, agentdir.Layout, agentdir.LiveIteration) {
	t.Helper()
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(agentsDir, "smoke")
	if err := os.MkdirAll(filepath.Dir(l.ShimSock()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ShimSock(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	st := &stubIterationStore{
		it:        agent.Iteration{ID: "it-1", Agent: "smoke", Status: "running"},
		owner:     persistedAgent(t, as, "smoke").ModuleView().Incarnation,
		sockPath:  l.ShimSock(),
		updateErr: updateErr,
	}
	m.cfg.iterationStore = st
	li := agentdir.LiveIteration{Agent: "smoke", ID: "it-1", ShimSock: l.ShimSock()}
	return m, st, l, li
}

func staleKillTarget(owner string) *runtime {
	// This runtime is separate from the registered one, so recovery skips
	// the abort branch that would require a running engine.
	return &runtime{engine: &Engine{incarnation: owner}}
}

// finalizePaths are the three call sites that must behave identically: they
// close the same window (socket gone before a committed terminal status) and
// keep the same fallback (socket kept when the commit fails).
var finalizePaths = []struct {
	name string
	run  func(m *Manager, l agentdir.Layout, li agentdir.LiveIteration, owner string) error
}{
	{"recordAdopted", func(m *Manager, l agentdir.Layout, li agentdir.LiveIteration, owner string) error {
		m.recordAdopted(l, li, owner, shim.IterationResult{ExitCode: 0})
		return nil
	}},
	{"recordStaleAdoption", func(m *Manager, l agentdir.Layout, li agentdir.LiveIteration, owner string) error {
		m.recordStaleAdoption(l, li, owner)
		return nil
	}},
	{"recoverStaleKill", func(m *Manager, l agentdir.Layout, li agentdir.LiveIteration, owner string) error {
		return m.recoverStaleKill(li.Agent, li.ID, staleKillTarget(owner), l, errors.New("shim unreachable"))
	}},
}

// A committed terminal status must never be observable while the shim socket is
// still on disk: the status is what every observer polls, so the socket has to
// go first. Moving os.Remove after the store write makes this fail.
func TestFinalizeIterationRemovesSocketBeforeCommittingTerminalStatus(t *testing.T) {
	t.Parallel()
	for _, p := range finalizePaths {
		t.Run(p.name, func(t *testing.T) {
			m, st, l, li := finalizeFixture(t, nil)
			if err := p.run(m, l, li, st.owner); err != nil {
				t.Fatalf("%s = %v, want nil", p.name, err)
			}
			if st.updates != 1 {
				t.Fatalf("FinalizeRunningIteration calls = %d, want 1", st.updates)
			}
			if st.committedStat == "running" || st.committedStat == "" {
				t.Fatalf("committed status = %q, want terminal", st.committedStat)
			}
			if st.sockAtCommit {
				t.Fatal("shim.sock was still on disk when the terminal status was committed")
			}
			if _, err := os.Stat(l.ShimSock()); !os.IsNotExist(err) {
				t.Fatalf("shim.sock after a committed status: %v, want removed", err)
			}
		})
	}
}

// The mirror image: when the store rejects the terminal status the iteration
// stays "running", so the shim.sock marker must survive. agentdir.ListLive
// finds an iteration to re-classify only by that marker, and without it the row
// is running forever and the orphaned session is never reaped. Dropping the
// rollback in finalizeIteration makes this fail.
//
// The assertions deliberately pin the whole sequence — a terminal status was
// attempted exactly once, the socket was already gone at that moment, nothing
// was committed, and the marker is back on disk afterwards — because the
// surviving marker alone is also what a finalizeIteration that does nothing at
// all would leave behind.
func TestFinalizeIterationKeepsSocketWhenTerminalStatusIsRejected(t *testing.T) {
	t.Parallel()
	for _, p := range finalizePaths {
		t.Run(p.name, func(t *testing.T) {
			m, st, l, li := finalizeFixture(t, errors.New("store is down"))
			err := p.run(m, l, li, st.owner)
			if p.name == "recoverStaleKill" {
				if err == nil || !errors.Is(err, st.updateErr) {
					t.Fatalf("%s = %v, want the store error", p.name, err)
				}
			}
			if st.updates != 1 {
				t.Fatalf("FinalizeRunningIteration calls = %d, want 1", st.updates)
			}
			if st.attemptedStat == "running" || st.attemptedStat == "" {
				t.Fatalf("attempted status = %q, want terminal", st.attemptedStat)
			}
			if st.sockAtCommit {
				t.Fatal("shim.sock was still on disk when the terminal status was attempted")
			}
			if st.committedStat != "" {
				t.Fatalf("committed status = %q, want nothing committed", st.committedStat)
			}
			if st.it.Status != "running" {
				t.Fatalf("iteration status = %q, want it left running", st.it.Status)
			}
			if _, err := os.Stat(l.ShimSock()); err != nil {
				t.Fatalf("shim.sock after a rejected status: %v, want kept for re-adoption", err)
			}
		})
	}
}

func TestRecoverStaleKillCASLossPreservesSuccessorSocket(t *testing.T) {
	t.Parallel()
	m, st, l, li := finalizeFixture(t, nil)
	const successor = "successor iteration socket"
	st.beforeCAS = func() {
		// The engine wins the terminal CAS and immediately launches a queued
		// successor on the same per-agent socket path before the manager learns
		// that its own CAS lost.
		st.it.Status = "done"
		if err := os.WriteFile(l.ShimSock(), []byte(successor), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The memory holds the focus of the iteration; only the writer whose
	// terminal write committed (here the engine) makes it forget it.
	m.noteIterationGoal(li.Agent, li.ID, "K", time.Now())

	if err := m.recoverStaleKill(li.Agent, li.ID, staleKillTarget(st.owner), l, errors.New("shim unreachable")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(l.ShimSock())
	if err != nil {
		t.Fatalf("successor shim socket was removed after stale-kill CAS loss: %v", err)
	}
	if string(got) != successor {
		t.Fatalf("successor shim socket = %q, want %q", got, successor)
	}
	if key, ok := m.iterationTask(li.Agent, li.ID); !ok || key != "K" {
		t.Fatalf("stale-kill CAS loser made the memory forget the iteration (%q, %v)", key, ok)
	}
}

func TestRecoverStaleKillAlreadyTerminalRemovesStaleSocket(t *testing.T) {
	t.Parallel()
	m, st, l, li := finalizeFixture(t, nil)
	st.it.Status = "done"

	if err := m.recoverStaleKill(li.Agent, li.ID, staleKillTarget(st.owner), l, errors.New("shim unreachable")); err != nil {
		t.Fatal(err)
	}
	if st.updates != 0 {
		t.Fatalf("terminal row CAS attempts = %d, want 0", st.updates)
	}
	if _, err := os.Stat(l.ShimSock()); !os.IsNotExist(err) {
		t.Fatalf("stale shim socket after already-terminal recovery = %v, want removed", err)
	}
}
