package tasks

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Ledger is the AI accounting of the core as Tasks uses it. modkit.Core
// satisfies it. SetAILimits replaces the module's whole set of spending
// limits and reports how many changed; the usage calls read the AI spending
// per label value. Its errors are classified as the Mailroom's are
// (MailUnreachable).
type Ledger interface {
	SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error)
	AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error)
	AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)
}

// SetLedger sets the AI accounting of the core Tasks registers its budgets
// with. Without one every call fails as a core not ready yet.
func (s *Service) SetLedger(l Ledger) { s.ledger = l }

// ledgerOrNone is the Ledger set, or one that answers errNoLedger.
func (s *core) ledgerOrNone() Ledger {
	if s.ledger == nil {
		return noLedger{}
	}
	return s.ledger
}

// errNoLedger is the error of every call of a service with no Ledger set: a
// core not ready yet.
var errNoLedger error = noLedgerError{}

type noLedgerError struct{}

func (noLedgerError) Error() string         { return "core is not ready: no ledger set" }
func (noLedgerError) CoreUnreachable() bool { return true }

// noLedger is the Ledger of a service none was set on.
type noLedger struct{}

func (noLedger) SetAILimits(context.Context, []modproto.AILimit) (int, error) { return 0, errNoLedger }

func (noLedger) AIUsageSum(context.Context, string, []modproto.AIUsageSet) (map[string]float64, error) {
	return nil, errNoLedger
}

func (noLedger) AIUsageByLabel(context.Context, modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return nil, errNoLedger
}
