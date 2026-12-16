package loop

import (
	"context"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// One slot per agent name survives engine restarts. Its lock serializes
// cancellation with the local iteration commit, never with the runner.
type automaticSlot struct {
	mu       sync.Mutex
	current  *automaticRequest
	life     <-chan struct{}
	sequence uint64
}

type automaticRequest struct {
	slot     *automaticSlot
	at       time.Time
	effect   store.ModuleEffect
	life     <-chan struct{}
	valid    func() bool
	selected bool // the idle engine is waiting on this timer
}

func (r *automaticRequest) live() bool {
	select {
	case <-r.life:
		return false
	default:
		return r.valid()
	}
}

// AutomaticIteration updates only an exact occurrence or replaces the current
// timer on arm. A late cancel cannot remove a newer request.
func (m *Manager) AutomaticIteration(req modproto.AutomaticIterationRequest, effect store.ModuleEffect, life <-chan struct{}, valid func() bool) (string, error) {
	at, err := store.ParseTime(req.At)
	if err != nil {
		return "", err
	}
	slot := &m.runtimes.locksFor(req.Agent).automatic
	next := &automaticRequest{slot: slot, at: at, effect: effect, life: life, valid: valid}
	slot.mu.Lock()
	state, changed, err := m.updateAutomatic(req, next)
	slot.mu.Unlock()
	if changed {
		m.wakeEngineConfig(req.Agent)
	}
	return state, err
}

func (m *Manager) updateAutomatic(req modproto.AutomaticIterationRequest, next *automaticRequest) (string, bool, error) {
	slot := next.slot
	// A status or cancel can overtake a timed-out arm before it reaches
	// the slot. Keep the high-water mark even when the slot is empty.
	live := next.live()
	if live {
		if slot.life == next.life && req.Sequence <= slot.sequence {
			return "", false, store.ErrStaleRequest
		}
		slot.life, slot.sequence = next.life, req.Sequence
	}
	done, err := m.cfg.Store.IterationRecorded(next.effect)
	if err != nil || done {
		return "started", false, err
	}
	if !live {
		return "", false, store.ErrModuleDisabled
	}
	if req.Action == "arm" {
		ag, err := m.cfg.Store.ModuleAgent(req.Agent)
		if err != nil {
			return "", false, err
		}
		if ag.ModuleView().Incarnation != req.Incarnation {
			return "", false, store.ErrAgentChanged
		}
	}
	old := slot.current
	if old != nil && old.effect.Occurrence == next.effect.Occurrence && old.effect.Incarnation == req.Incarnation && old.effect != next.effect {
		return "", false, store.ErrEffectConflict
	}
	if old != nil && old.effect == next.effect && old.live() {
		if req.Action == "cancel" || (!old.selected && !old.at.After(m.cfg.Clock())) {
			slot.current = nil
			return "missed", true, nil
		}
		return "armed", false, nil
	}
	if req.Action != "arm" || !next.at.After(m.cfg.Clock()) {
		return "missed", false, nil
	}
	slot.current = next
	return "armed", true, nil
}

type timerKey struct {
	rule    string
	request *automaticRequest
	revoked <-chan struct{}
}

func (k timerKey) disarm() {
	if r := k.request; r != nil {
		r.slot.mu.Lock()
		r.selected = false
		r.slot.mu.Unlock()
	}
}

func (e *Engine) automaticTimer(now time.Time, wait time.Duration, key timerKey, armed bool) (time.Duration, timerKey, bool) {
	if e.automatic == nil {
		return wait, key, armed
	}
	slot := e.automatic
	slot.mu.Lock()
	defer slot.mu.Unlock()
	r := slot.current
	if r == nil || r.effect.Incarnation != e.incarnation {
		return wait, key, armed
	}
	if !r.live() || !r.at.After(now) {
		slot.current = nil
		return wait, key, armed
	}
	if d := r.at.Sub(now); !armed || d <= wait {
		r.selected = true
		return d, timerKey{request: r, revoked: r.life}, true
	}
	return wait, key, armed
}

func (e *Engine) fireAutomatic(ctx context.Context, r *automaticRequest) {
	slot := r.slot
	slot.mu.Lock()
	if slot.current != r {
		slot.mu.Unlock()
		return
	}
	slot.mu.Unlock()
	defer func() {
		slot.mu.Lock()
		if slot.current == r {
			slot.current = nil
		}
		slot.mu.Unlock()
	}()
	if !e.iterates() || !r.live() || e.ag.ModuleView().Incarnation != e.incarnation {
		return
	}
	e.runGuarded(ctx, TriggerSchedule, "", &launchGuard{request: r})
}

func (e *Engine) createLaunch(it agent.Iteration, r *automaticRequest) error {
	if r == nil {
		return e.store.CreateOwnedIteration(it, e.incarnation)
	}
	r.slot.mu.Lock()
	defer r.slot.mu.Unlock()
	if r.slot.current != r {
		return store.ErrAgentChanged
	}
	defer func() { r.slot.current = nil }()
	return e.store.CreateAutomaticIteration(it, r.effect, func(a agent.Agent) bool {
		return agentIterates(a) && r.live()
	})
}
