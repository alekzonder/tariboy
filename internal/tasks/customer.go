package tasks

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

// TEMPORARY bootstrap discovery, to be replaced in PR6a/PR7 when the tasks
// module owns its database and a core route (service_routes) reports the
// customer principals: while Tasks is embedded, the core's first-run
// adoption discovers the previous customer principals from the task tables
// themselves, before its write transaction opens. DiscoverCustomerPrincipals
// returns the distinct tasks.customer values plus the account principal,
// excluding current, in deterministic (sorted) order. current and account
// are full principals (user:<login>).
func DiscoverCustomerPrincipals(ctx context.Context, db *sql.DB, current, account string) ([]string, error) {
	current = strings.TrimSpace(current)
	seen := map[string]bool{}
	if current != "" {
		seen[current] = true
	}
	var out []string
	add := func(principal string) {
		principal = strings.TrimSpace(principal)
		if principal == "" || seen[principal] {
			return
		}
		seen[principal] = true
		out = append(out, principal)
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT customer FROM tasks`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var principal string
		if err := rows.Scan(&principal); err != nil {
			rows.Close()
			return nil, err
		}
		add(principal)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	add(account)
	sort.Strings(out)
	return out, nil
}

// OpenWaitPrincipals returns the distinct expected principals of the waits
// still open. The daemon's startup orphan cleanup uses it to leave a wait
// on a principal whose rename is still unapplied to the follower.
func OpenWaitPrincipals(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT expected_principal FROM task_waiting_for WHERE resolved_at = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var principal string
		if err := rows.Scan(&principal); err != nil {
			return nil, err
		}
		out = append(out, principal)
	}
	return out, rows.Err()
}

// ApplyCustomerRename rewrites every task reference to previous so it names
// current instead, in one transaction: tasks.customer, author and assignee,
// the expected and requesting principals of open and closed waits, comment
// authors, event actors, and the channel of notifications not sent yet. No
// other principal-bearing table changes. The statements match on the
// previous principal only, so applying the same rename again (a replayed
// event) changes nothing.
func ApplyCustomerRename(ctx context.Context, db *sql.DB, previous, current string) error {
	previous = strings.TrimSpace(previous)
	current = strings.TrimSpace(current)
	if previous == "" || current == "" || previous == current {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statements := []string{
		`UPDATE tasks SET customer = ? WHERE customer = ?`,
		`UPDATE task_waiting_for SET expected_principal = ? WHERE expected_principal = ?`,
		`UPDATE task_waiting_for SET requesting_principal = ? WHERE requesting_principal = ?`,
		`UPDATE tasks SET author = ? WHERE author = ?`,
		`UPDATE tasks SET assignee = ? WHERE assignee = ?`,
		`UPDATE task_comments SET author = ? WHERE author = ?`,
		`UPDATE task_events SET actor = ? WHERE actor = ?`,
		`UPDATE task_notification_outbox SET channel = ? WHERE channel = ? AND published_at = ''`,
	}
	for _, query := range statements {
		if _, err := tx.ExecContext(ctx, query, current, previous); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ApplyCustomerRename is ApplyCustomerRename on the service's database.
func (s *Service) ApplyCustomerRename(ctx context.Context, previous, current string) error {
	return ApplyCustomerRename(ctx, s.db, previous, current)
}

// ResyncCustomerAdoption is the full adoption a resync after an expired
// event cursor runs: it discovers every previous customer principal still
// present (see DiscoverCustomerPrincipals) and applies each rename to the
// service's customer principal. account is the full account principal
// (user:<login>) the daemon derived from its account. A resync with only
// the current principal present changes nothing.
func (s *Service) ResyncCustomerAdoption(ctx context.Context, account string) error {
	current := userPrincipal(s.customer)
	previous, err := DiscoverCustomerPrincipals(ctx, s.db, current, account)
	if err != nil {
		return err
	}
	for _, principal := range previous {
		if err := ApplyCustomerRename(ctx, s.db, principal, current); err != nil {
			return err
		}
	}
	return nil
}
