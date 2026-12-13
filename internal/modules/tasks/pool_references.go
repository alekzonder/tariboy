package tasksmodule

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// preparePoolReferences runs under the SDK workdir lock before
// serving work or snapshots. The caller must discard the service on failure.
// Only a verified installation can release references on the core.
func (db *database) preparePoolReferences(ctx context.Context, svc *tasks.Service, client *modkit.Client, verifyPair func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	verified := verifyPair != nil && verifyPair(ctx) == nil
	if err := ctx.Err(); err != nil {
		return err
	}
	if !verified {
		return errors.New("cannot verify private tasks installation")
	}
	if client == nil || svc == nil || db.goals == nil || !db.goals.private {
		return errors.New("missing private tasks service or client")
	}
	reader, err := modkit.NewStrictGoalReader(client)
	if err != nil {
		return err
	}
	svc.SetReader(db.reader)
	svc.SetAgentSource(reader)
	return svc.InitPoolReferences(ctx, reader, db.goals.ownerRevisionTx)
}
