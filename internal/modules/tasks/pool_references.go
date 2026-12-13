package tasksmodule

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// preparePoolReferences runs under the SDK workdir lock after import, before
// serving work or snapshots. The caller must discard the service on failure.
// Receipts prove completion only. The installation must verify the pair.
func (db *database) preparePoolReferences(ctx context.Context, svc *tasks.Service, client *modkit.Client, verifyPair func(context.Context) error) error {
	if err := verifyHandoverPair(ctx, verifyPair); err != nil {
		return err
	}
	if client == nil || svc == nil {
		return errors.New("missing private tasks service or client")
	}
	state, err := db.readHandoverState(ctx)
	if err != nil {
		return err
	}
	if !state.ready || state.confirmed != len(handoverTables) {
		return errors.New("incomplete tasks handover")
	}
	core, err := modkit.NewStrictHandover(client)
	if err != nil {
		return err
	}
	for _, table := range handoverTables {
		done, err := probeHandover(ctx, core, table)
		if err != nil {
			return err
		}
		if !done {
			return errors.New("missing core handover receipt")
		}
	}
	svc.SetReader(db.reader)
	svc.SetAgentSource(client)
	return svc.InitPoolReferences(ctx, client)
}
