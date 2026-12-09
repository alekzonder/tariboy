package mail

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/store"
)

// DeadModuleRemoved is the dead reason of a letter to a module address that
// the module had not received when it was removed.
const DeadModuleRemoved = "module_removed"

// AddressNamePattern is what the name of a module address (<scheme>:<name>)
// must match.
const AddressNamePattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`

var addressNameRE = regexp.MustCompile(AddressNamePattern)

// coreSchemes are the recipient schemes mail resolves itself; any other
// scheme names a module address (plugins.CoreAddressSchemes holds the same
// list for the manifest check).
var coreSchemes = []string{"agent", "group", "plugin", "queue", "system", "user"}

// UndeliveredSQL is true for a mail row a module has not received yet.
const UndeliveredSQL = `(mail.seq > COALESCE((SELECT c.delivered_seq FROM mail_address_cursors c
	JOIN mail_addresses a ON a.module = c.module WHERE a.address = mail.recipient), 0)
	AND EXISTS (SELECT 1 FROM mail_addresses a WHERE a.address = mail.recipient))`

// ValidAddressName reports whether name is a valid name of a module address.
func ValidAddressName(name string) bool { return addressNameRE.MatchString(name) }

// moduleScheme reports whether p is <scheme>:<name> with a scheme that is not
// one of the core's: a module address, if a module registered it.
func moduleScheme(p string) bool {
	scheme, _, ok := strings.Cut(p, ":")
	return ok && !slices.Contains(coreSchemes, scheme)
}

func errAddressTaken(address string) error {
	return newError(http.StatusConflict, "address_taken", "address %q belongs to another module", address)
}

// moduleAddressExists reports whether a module registered address.
func (m *Mail) moduleAddressExists(address string) (bool, error) {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM mail_addresses WHERE address = ?`, address).Scan(&n)
	return n > 0, err
}

// SetAddresses replaces the addresses of module with addresses. An address
// another module owns refuses the whole call with address_taken. The first
// address of a module creates its cursor at the current position, so no
// earlier letter is ever for it; an existing cursor is kept.
func (m *Mail) SetAddresses(module string, addresses []string) error {
	return m.addressTx(func(tx *sql.Tx, now string) error {
		keep := map[string]bool{}
		for _, a := range addresses {
			keep[a] = true
			if err := insertAddress(tx, module, a, now); err != nil {
				return err
			}
		}
		held, err := heldAddresses(tx, module)
		if err != nil {
			return err
		}
		for _, a := range held {
			if keep[a] {
				continue
			}
			if _, err := tx.Exec(`DELETE FROM mail_addresses WHERE address = ? AND module = ?`, a, module); err != nil {
				return err
			}
		}
		return startCursor(tx, module, len(addresses) > 0)
	})
}

// AddAddress registers address for module; it is a no-op when module holds
// it already and address_taken when another module does.
func (m *Mail) AddAddress(module, address string) error {
	return m.addressTx(func(tx *sql.Tx, now string) error {
		if err := insertAddress(tx, module, address, now); err != nil {
			return err
		}
		return startCursor(tx, module, true)
	})
}

// RemoveAddress removes address when module holds it; anything else is a
// no-op. The cursor stays.
func (m *Mail) RemoveAddress(module, address string) error {
	_, err := m.db.Exec(`DELETE FROM mail_addresses WHERE address = ? AND module = ?`, address, module)
	return err
}

// AddressCount is the number of addresses module holds.
func (m *Mail) AddressCount(module string) (int, error) {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM mail_addresses WHERE module = ?`, module).Scan(&n)
	return n, err
}

// Position is the highest seq mail has written, 0 when it has written none.
func (m *Mail) Position() (int64, error) {
	var seq int64
	err := m.db.QueryRow(positionSQL).Scan(&seq)
	return seq, err
}

const positionSQL = `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'mail'), 0)`

// Undelivered returns, in seq order, at most limit letters to the addresses
// of module past its cursor. The rows are read in full before it returns.
func (m *Mail) Undelivered(module string, limit int) ([]Letter, error) {
	rows, err := m.db.Query(`SELECT `+letterColumns+` FROM mail
		WHERE recipient IN (SELECT address FROM mail_addresses WHERE module = ?)
		AND seq > COALESCE((SELECT delivered_seq FROM mail_address_cursors WHERE module = ?), 0)
		ORDER BY seq LIMIT ?`, module, module, limit)
	if err != nil {
		return nil, err
	}
	return scanLetters(rows)
}

// MarkDelivered moves the cursor of module to seq; it never moves back.
func (m *Mail) MarkDelivered(module string, seq int64) error {
	_, err := m.db.Exec(`UPDATE mail_address_cursors SET delivered_seq = MAX(delivered_seq, ?) WHERE module = ?`, seq, module)
	return err
}

// RemoveModule deletes the module's addresses and cursor and marks its
// undelivered letters dead with reason DeadModuleRemoved.
func (m *Mail) RemoveModule(module string) (dead int, err error) {
	tx, err := m.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT `+letterColumns+` FROM mail WHERE recipient IN
		(SELECT address FROM mail_addresses WHERE module = ?) AND `+UndeliveredSQL+` ORDER BY seq`, module)
	if err != nil {
		return 0, err
	}
	letters, err := scanLetters(rows)
	if err != nil {
		return 0, err
	}
	at := store.FormatTime(m.now())
	var w written
	for _, l := range letters {
		if err := markDead(tx, l.ID, DeadModuleRemoved, at); err != nil {
			return 0, err
		}
		l.DeadAt, l.DeadReason, l.AnsweredAt = at, DeadModuleRemoved, at
		w.hints = append(w.hints, l)
		w.audits = append(w.audits, letterAudit("mail_dead", l, map[string]any{"reason": DeadModuleRemoved}))
	}
	for _, q := range []string{`DELETE FROM mail_addresses WHERE module = ?`, `DELETE FROM mail_address_cursors WHERE module = ?`} {
		if _, err := tx.Exec(q, module); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	m.emit(w)
	return len(letters), nil
}

// addressTx runs fn in one write transaction.
func (m *Mail) addressTx(fn func(tx *sql.Tx, now string) error) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx, store.FormatTime(m.now())); err != nil {
		return err
	}
	return tx.Commit()
}

// insertAddress registers address for module inside tx; address_taken when
// another module holds it.
func insertAddress(tx *sql.Tx, module, address, now string) error {
	var owner string
	err := tx.QueryRow(`SELECT module FROM mail_addresses WHERE address = ?`, address).Scan(&owner)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec(`INSERT INTO mail_addresses(address, module, created_at) VALUES (?,?,?)`, address, module, now)
		return err
	case err != nil:
		return err
	case owner != module:
		return errAddressTaken(address)
	}
	return nil
}

func heldAddresses(tx *sql.Tx, module string) ([]string, error) {
	rows, err := tx.Query(`SELECT address FROM mail_addresses WHERE module = ?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// startCursor creates the cursor of module at the current position when it
// has none and create is true. It runs in the transaction that inserts the
// module's first address: with one write connection, a letter to that
// address is written after this commit and gets a seq above the cursor.
func startCursor(tx *sql.Tx, module string, create bool) error {
	if !create {
		return nil
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO mail_address_cursors(module, delivered_seq) VALUES (?, (`+positionSQL+`))`, module)
	return err
}
