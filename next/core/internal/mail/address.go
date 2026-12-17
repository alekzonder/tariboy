// Package mail binds mailbox identities to active runtime principals.
package mail

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/module"
)

var ErrUnknown = errors.New("unknown mailbox")

const Operator = "operator:local"

func Check(ctx context.Context, tx *sql.Tx, address string) error {
	if address == Operator {
		return nil
	}
	if name, ok := strings.CutPrefix(address, "module:"); ok {
		if found, err := module.Installed(ctx, tx, name); err != nil || found {
			return err
		}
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
	return ErrUnknown
}
