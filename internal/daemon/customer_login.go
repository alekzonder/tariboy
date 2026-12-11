package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
)

const customerLoginKey = "customer_login"

// resolveCustomerLogin returns the persisted customer login, adopting
// DefaultCustomerLogin on first run. Adoption carries existing $USER-derived
// state over to the new principal: discovery of the previous principals
// (tasks.DiscoverCustomerPrincipals) runs before the core write transaction,
// and the transaction itself touches only the customer's mail, the persisted
// login and one customer.renamed event per previous principal, in
// deterministic order. The tasks module's follower applies each event to the
// task tables; a restart after this transaction committed but before the
// follower applied an event replays it from the log.
func resolveCustomerLogin(st *store.Store) (string, error) {
	if value, ok, err := st.ConfigGet(customerLoginKey); err != nil {
		return "", err
	} else if login := strings.TrimSpace(value); ok && login != "" {
		return login, nil
	}
	login := tasks.DefaultCustomerLogin
	current := "user:" + login
	previous, err := tasks.DiscoverCustomerPrincipals(context.Background(), st.DB, current, "user:"+accountCustomerLogin())
	if err != nil {
		return "", err
	}
	tx, err := st.DB.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	for _, principal := range previous {
		if err := adoptCustomerMail(tx, principal, current); err != nil {
			return "", err
		}
		if err := modevents.AppendTx(tx, modproto.EventCustomerRenamed, "", map[string]any{
			"previous": principal, "current": current,
		}, time.Now()); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(`INSERT INTO daemon_config(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, customerLoginKey, login); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return login, nil
}

// adoptCustomerMail rewrites the letters to and from the previous principal
// so they name the current one. It is the core's whole part of the adoption:
// the task tables are rewritten by the tasks module from the
// customer.renamed event written beside these updates.
func adoptCustomerMail(tx *sql.Tx, previous, current string) error {
	for _, query := range []string{
		`UPDATE mail SET sender = ? WHERE sender = ?`,
		`UPDATE mail SET recipient = ? WHERE recipient = ?`,
	} {
		if _, err := tx.Exec(query, current, previous); err != nil {
			return err
		}
	}
	return nil
}

// pendingCustomerWaits reports whether any open wait names a previous
// principal of a customer.renamed event past cursor (the customer
// follower's saved cursor, read through the task service). The startup
// orphan cleanup consults it: a wait on a principal whose rename is still
// unapplied is renamed by the follower, not orphaned.
func pendingCustomerWaits(db *sql.DB, cursor int64) (bool, error) {
	rows, err := db.Query(`SELECT data FROM module_events WHERE type = ? AND seq > ? ORDER BY seq`,
		modproto.EventCustomerRenamed, cursor)
	if err != nil {
		return false, err
	}
	previous := map[string]bool{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return false, err
		}
		var data modproto.CustomerRenamed
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			continue
		}
		if data.Previous != "" {
			previous[data.Previous] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	// Close before the next query: the store's writer pool has one
	// connection, which the open rows would still hold.
	if err := rows.Close(); err != nil {
		return false, err
	}
	if len(previous) == 0 {
		return false, nil
	}
	open, err := tasks.OpenWaitPrincipals(context.Background(), db)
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

// accountCustomerLogin is the $USER-derived login older daemons used as the
// customer principal. It now only names the state that first-run reconciliation
// has to carry over to DefaultCustomerLogin.
func accountCustomerLogin() string {
	if current, err := user.Current(); err == nil {
		if login := strings.TrimSpace(current.Username); login != "" {
			if i := strings.LastIndexAny(login, `\/`); i >= 0 {
				login = login[i+1:]
			}
			if login != "" {
				return login
			}
		}
	}
	for _, key := range []string{"LOGNAME", "USER"} {
		if login := strings.TrimSpace(os.Getenv(key)); login != "" {
			return login
		}
	}
	return "customer"
}
