package tasksmodule

import (
	"context"
	"database/sql"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// DiscoverCustomerPrincipals runs before the core adoption transaction and
// module registration. Until PR 7 the task tables share the daemon database.
func DiscoverCustomerPrincipals(ctx context.Context, db *sql.DB, current, account string) ([]string, error) {
	return tasks.DiscoverCustomerPrincipals(ctx, db, current, account)
}

// pendingCustomerWaits reports whether a pending rename protects an open wait
// from startup orphan cleanup.
func pendingCustomerWaits(ctx context.Context, db *sql.DB, previous map[string]bool) (bool, error) {
	if len(previous) == 0 {
		return false, nil
	}
	open, err := tasks.OpenWaitPrincipals(ctx, db)
	if err != nil {
		return false, err
	}
	for _, principal := range open {
		if previous[principal] {
			return true, nil
		}
	}
	return false, nil
}
