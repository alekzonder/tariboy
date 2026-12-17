// Package mail binds mailbox identities to active runtime principals.
package mail

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/core/internal/agent"
)

const Operator = "operator:local"

func Check(ctx context.Context, tx *sql.Tx, address string) error {
	if address == Operator {
		return nil
	}
	if name, ok := strings.CutPrefix(address, "agent:"); ok {
		_, err := agent.Get(ctx, tx, name)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return errors.New("unknown mailbox")
}
