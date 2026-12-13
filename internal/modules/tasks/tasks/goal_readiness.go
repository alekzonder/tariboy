package tasks

import (
	"context"
	"sync/atomic"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// GoalReadiness belongs to one private runtime. The reader installs a fresh
// pass after each recovery, even when the owner epoch and cursor are unchanged.
// Ordinary cursor saves leave active operations alone.
type GoalReadiness struct {
	current atomic.Pointer[GoalPass]
}

type GoalPass struct {
	closes atomic.Bool
}

type goalPassKey struct{}

// BeginGoalRecovery binds publication and assignment to the same reader.
// Only an initialized private service has a pool reference state.
func (s *Service) BeginGoalRecovery() *GoalReadiness {
	if s.poolRefs == nil || s.readiness != nil {
		panic("invalid private Goal runtime")
	}
	s.readiness = &GoalReadiness{}
	return s.readiness
}

func (g *GoalReadiness) Block() {
	if g != nil {
		g.current.Store(nil)
	}
}
func (g *GoalReadiness) Open() {
	if g != nil {
		g.current.Store(&GoalPass{})
	}
}

func CapturedGoalPass(ctx context.Context) *GoalPass {
	p, _ := ctx.Value(goalPassKey{}).(*GoalPass)
	return p
}

func (p *GoalPass) Bind(ctx context.Context) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, goalPassKey{}, p)
}

// Admit captures the pass once. Nested calls may never renew a stale pass.
func (g *GoalReadiness) Admit(ctx context.Context) (context.Context, error) {
	if g == nil {
		return ctx, nil
	}
	p := g.current.Load()
	if p == nil {
		return ctx, modkit.ErrCoreNotReady
	}
	if old := CapturedGoalPass(ctx); old != nil {
		if old != p {
			return ctx, modkit.ErrCoreNotReady
		}
		return ctx, nil
	}
	return p.Bind(ctx), nil
}

func (g *GoalReadiness) Check(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if p := CapturedGoalPass(ctx); p == nil || p != g.current.Load() {
		return modkit.ErrCoreNotReady
	}
	return ctx.Err()
}

// FinishCloses allows delivery only after the publisher has visited due
// closes. A superseded publisher can only affect its own retired pass.
func (g *GoalReadiness) FinishCloses(ctx context.Context) bool {
	return g != nil && g.Check(ctx) == nil && CapturedGoalPass(ctx).closes.CompareAndSwap(false, true)
}

func (g *GoalReadiness) Delivery(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if err := g.Check(ctx); err != nil {
		return err
	}
	if !CapturedGoalPass(ctx).closes.Load() {
		return modkit.ErrCoreNotReady
	}
	return nil
}

// Cover stale, eager and outbox closes at the actual call boundary.
type admittedCloses struct {
	Mailroom
	gate *GoalReadiness
}

func (m admittedCloses) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	ctx, err := m.gate.Admit(ctx)
	if err != nil {
		return 0, err
	}
	return m.Mailroom.CloseMail(ctx, req)
}
