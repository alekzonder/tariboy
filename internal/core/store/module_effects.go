package store

import (
	"database/sql"
	"errors"
)

var (
	ErrStaleRequest   = errors.New("superseded module request")
	ErrEffectConflict = errors.New("occurrence already used with a different payload")
	ErrModuleDisabled = errors.New("module disabled")
)

// ModuleEffect is the durable identity of a single committed effect.
type ModuleEffect struct {
	Publisher, Incarnation, Effect, Occurrence, Digest string
}

// Recorded checks the receipt before any recipient lookup or other preparation.
func (e ModuleEffect) Recorded(db interface{ QueryRow(string, ...any) *sql.Row }) (bool, error) {
	var digest string
	err := db.QueryRow(`SELECT digest FROM module_effects WHERE publisher=? AND incarnation=? AND effect=? AND occurrence=?`, e.Publisher, e.Incarnation, e.Effect, e.Occurrence).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if digest != e.Digest {
		return false, ErrEffectConflict
	}
	return true, nil
}

// Record runs under the single writer with the effect. True means a prior
// commit already succeeded and the caller must skip all work.
func (e ModuleEffect) Record(tx *sql.Tx) (bool, error) {
	if seen, err := e.Recorded(tx); err != nil || seen {
		return seen, err
	}
	var disabled bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM module_disabled_periods WHERE module IN ('',?) AND enabled_at='')`, e.Publisher).Scan(&disabled); err != nil {
		return false, err
	}
	if disabled {
		return false, ErrModuleDisabled
	}
	_, err := tx.Exec(`INSERT INTO module_effects(publisher,incarnation,effect,occurrence,digest) VALUES(?,?,?,?,?)`, e.Publisher, e.Incarnation, e.Effect, e.Occurrence, e.Digest)
	return false, err
}
