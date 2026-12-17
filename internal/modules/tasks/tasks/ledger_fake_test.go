package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	basestore "github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// sumLedger is the Ledger of the in-package tests: it answers AIUsageSum
// with the core's sum (ailimits.Store.Sum) over the test's store, and
// refuses what POST ai/usage/sum refuses. A call that arrives while the
// service holds the single write connection (an open transaction) fails the
// test: the service must release its writer before calling the core. With
// down set every call fails as a core that is not listening; with omit set
// the answer leaves out the first set's sum. during runs once inside the
// next sum call, after the probe, before the sum.
type sumLedger struct {
	t      testing.TB
	db     *sql.DB
	core   *basestore.Store
	sums   *ailimits.Store
	mu     sync.Mutex
	calls  int
	sets   []int
	down   bool
	omit   bool
	during func()
}

// withLedger sets a sumLedger on svc with a private writer probe and core usage.
func withLedger(t testing.TB, svc *Service, core *basestore.Store) {
	l := &sumLedger{t: t, db: svc.db, core: core, sums: ailimits.New(core)}
	svc.SetLedger(l)
}

func (l *sumLedger) SetAILimits(context.Context, []modproto.AILimit) (int, error) { return 0, nil }

func (l *sumLedger) AIUsageByLabel(context.Context, modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return nil, errors.New("the in-package ledger does not read usage rows")
}

func (l *sumLedger) AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error) {
	l.mu.Lock()
	l.calls++
	l.sets = append(l.sets, len(sets))
	down, omit, during := l.down, l.omit, l.during
	l.during = nil
	l.mu.Unlock()
	if down {
		return nil, coreDown{}
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var one int
	if err := l.db.QueryRowContext(probe, `SELECT 1`).Scan(&one); err != nil {
		l.t.Errorf("AIUsageSum was called while the database was held: %v", err)
		return nil, err
	}
	if len(sets) > 1000 {
		return nil, answerError("at most 1000 sets")
	}
	if during != nil {
		during()
	}
	out := make(map[string]float64, len(sets))
	for _, set := range sets {
		if _, ok := out[set.ID]; ok || set.ID == "" {
			return nil, answerError(fmt.Sprintf("set id %q is repeated or empty", set.ID))
		}
		sum, err := l.sums.Sum(label, set.Values)
		if err != nil {
			return nil, err
		}
		out[set.ID] = sum
	}
	if omit && len(sets) > 0 {
		delete(out, sets[0].ID)
	}
	return out, nil
}

// callCount is the number of AIUsageSum calls so far.
func (l *sumLedger) callCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

func (l *sumLedger) setDown(down bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = down
}

// setOmit makes every answer leave out the sum of its first set.
func (l *sumLedger) setOmit(omit bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.omit = omit
}

// onNextSum makes f run inside the next AIUsageSum call.
func (l *sumLedger) onNextSum(f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.during = f
}
