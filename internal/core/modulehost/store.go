// Package modules is the external module host: tariboyd owns the
// lifecycle of executable modules installed under <base>/modules/<name>/. It
// starts, supervises (health/backoff/graceful stop), and connects the two
// mail module types (mail-source sends letters in, mail-sink receives the
// letters of its inbox). store.go owns the persisted modules table so enabled modules are
// re-launched after a restart.
package modulehost

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/store"
)

// Record is one installed module's persisted metadata + lifecycle state.
type Record struct {
	Name            string
	Version         string
	Types           []string
	ProtocolVersion int
	Exec            string
	SourcePath      string
	Mail            MailCaps
	Enabled         bool
	InstalledAt     string
	State           string // installed | running | unhealthy | stopped
	Health          string // json blob
	// Bundled marks a module shipped with tariboy and installed by
	// EnsureBundled; an operator install from a path is never bundled.
	Bundled        bool
	installationID string
	manifestHash   string
	grants         string
}

type Store struct {
	db    *sql.DB
	clock func() time.Time
}

func NewStore(s *store.Store, clock func() time.Time) *Store {
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: s.DB, clock: clock}
}

type recordWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func (s *Store) Upsert(r Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.upsert(tx, r); err != nil {
		return err
	}
	if err := clearApproval(tx, r.Name); err != nil {
		return err
	}
	if r.manifestHash != "" {
		if _, err := tx.Exec("INSERT INTO module_approvals(name,version,manifest_sha256,grants) VALUES(?,?,?,?)", r.Name, r.Version, r.manifestHash, r.grants); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) upsert(w recordWriter, r Record) error {
	types, _ := json.Marshal(r.Types)
	chans, _ := json.Marshal(r.Mail)
	installed := r.InstalledAt
	if installed == "" {
		installed = store.FormatTime(s.clock())
	} else {
		installed, _ = store.NormalizeTimeValue(installed)
	}
	if r.State == "" {
		r.State = "installed"
	}
	if r.Health == "" {
		r.Health = "{}"
	}
	_, err := w.Exec(`INSERT INTO modules
		(name, version, types, protocol_version, exec, source_path, mail, enabled, installed_at, state, health, bundled, installation_id)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET
			version=excluded.version, types=excluded.types, protocol_version=excluded.protocol_version,
			exec=excluded.exec, source_path=excluded.source_path, mail=excluded.mail,
			enabled=excluded.enabled, state=excluded.state, health=excluded.health, bundled=excluded.bundled`,
		r.Name, r.Version, string(types), r.ProtocolVersion, r.Exec, r.SourcePath, string(chans),
		boolToInt(r.Enabled), installed, r.State, r.Health, boolToInt(r.Bundled), r.installationID)
	if err != nil {
		return err
	}
	return s.setDisabled(w, r.Name, !r.Enabled)
}

func (s *Store) Get(name string) (Record, bool, error) {
	row := s.db.QueryRow(`SELECT name, version, types, protocol_version, exec, source_path,
		mail, enabled, installed_at, state, health, bundled, installation_id,
		COALESCE(manifest_sha256, ''), COALESCE(grants, '')
		FROM modules LEFT JOIN module_approvals USING(name, version) WHERE name=?`, name)
	r, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	return r, true, nil
}

func (s *Store) List() ([]Record, error) {
	rows, err := s.db.Query(`SELECT name, version, types, protocol_version, exec, source_path,
		mail, enabled, installed_at, state, health, bundled, installation_id,
		COALESCE(manifest_sha256, ''), COALESCE(grants, '')
		FROM modules LEFT JOIN module_approvals USING(name, version) ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SetEnabled(name string, enabled bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE modules SET enabled=? WHERE name=?`, boolToInt(enabled), name)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := s.setDisabled(tx, name, !enabled); err != nil {
		return err
	}
	return tx.Commit()
}

// SetModulesOff runs before any modules start, including on an empty installation.
func (s *Store) SetModulesOff(off bool) error {
	return s.setDisabled(s.db, "", off)
}

func (s *Store) setDisabled(w recordWriter, name string, disabled bool) error {
	now := store.FormatTime(s.clock())
	if disabled {
		_, err := w.Exec(`INSERT INTO module_disabled_periods(module,disabled_at) VALUES(?,?)
 ON CONFLICT(module) WHERE enabled_at='' DO NOTHING`, name, now)
		return err
	}
	_, err := w.Exec(`UPDATE module_disabled_periods SET enabled_at=max(disabled_at,?) WHERE module=? AND enabled_at=''`, now, name)
	return err
}

func (s *Store) SetActiveVersion(name, version string) error {
	return setActiveVersion(s.db, name, version)
}

func setActiveVersion(w recordWriter, name, version string) error {
	if version == "" {
		return fmt.Errorf("module %s has empty version", name)
	}
	_, err := w.Exec(`INSERT INTO module_active_versions(name,version) VALUES(?,?)
		ON CONFLICT(name) DO UPDATE SET version=excluded.version`, name, version)
	return err
}

func (s *Store) ActiveVersion(name string) (string, bool, error) {
	var version string
	err := s.db.QueryRow(`SELECT version FROM module_active_versions WHERE name=?`, name).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return version, true, nil
}

func (s *Store) ClearActiveVersion(name string) error {
	_, err := s.db.Exec(`DELETE FROM module_active_versions WHERE name=?`, name)
	return err
}

func (s *Store) SetState(name, state, healthJSON string) error {
	if healthJSON == "" {
		healthJSON = "{}"
	}
	_, err := s.db.Exec(`UPDATE modules SET state=?, health=? WHERE name=?`, state, healthJSON, name)
	return err
}

func (s *Store) Delete(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := clearApproval(tx, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM modules WHERE name=?`, name); err != nil {
		return err
	}
	return tx.Commit()
}

func clearApproval(tx *sql.Tx, name string) error {
	_, err := tx.Exec("DELETE FROM module_approvals WHERE name=?", name)
	return err
}

// AddTombstone records that the operator removed the bundled module name, so
// EnsureBundled does not install it again.
func (s *Store) AddTombstone(name string) error {
	_, err := s.db.Exec(`INSERT INTO module_tombstones(name, removed_at) VALUES(?,?)
		ON CONFLICT(name) DO UPDATE SET removed_at=excluded.removed_at`, name, store.FormatTime(s.clock()))
	return err
}

// HasTombstone reports whether the operator removed the bundled module name.
func (s *Store) HasTombstone(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM module_tombstones WHERE name=?`, name).Scan(&n)
	return n > 0, err
}

// ClearTombstone forgets the removal of name; a missing tombstone is no error.
func (s *Store) ClearTombstone(name string) error {
	_, err := s.db.Exec(`DELETE FROM module_tombstones WHERE name=?`, name)
	return err
}

type rowScanner interface{ Scan(dest ...any) error }

func scanRecord(row rowScanner) (Record, error) {
	var r Record
	var types, chans string
	var enabled, bundled int
	if err := row.Scan(&r.Name, &r.Version, &types, &r.ProtocolVersion, &r.Exec, &r.SourcePath,
		&chans, &enabled, &r.InstalledAt, &r.State, &r.Health, &bundled, &r.installationID, &r.manifestHash, &r.grants); err != nil {
		return Record{}, err
	}
	if err := json.Unmarshal([]byte(types), &r.Types); err != nil {
		return Record{}, fmt.Errorf("module %s: bad types json: %w", r.Name, err)
	}
	if err := json.Unmarshal([]byte(chans), &r.Mail); err != nil {
		return Record{}, fmt.Errorf("module %s: bad mail json: %w", r.Name, err)
	}
	r.Enabled = enabled != 0
	r.Bundled = bundled != 0
	return r, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Claim a fresh installation before publishing any files. If the daemon
// exits during placement, startup can finish installing the selected ID.
func (s *Store) createSupervised(r Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkNoSupervisedOwner(tx, r.Name); err != nil {
		return err
	}
	if err := s.upsert(tx, r); err != nil {
		return err
	}
	if err := setActiveVersion(tx, r.Name, r.Version); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM module_tombstones WHERE name=?", r.Name); err != nil {
		return err
	}
	return tx.Commit()
}

// Both removal transactions must select the same installed owner, including
// the active version. A retry may find none of its files.
const supervisedOwner = `name=? AND bundled=1 AND installation_id=? AND version=? AND exec=? AND protocol_version=?
 AND version=(SELECT version FROM module_active_versions WHERE name=modules.name)`

func changeSupervisedOwner(tx *sql.Tx, q string, r Record) error {
	result, err := tx.Exec(q, r.Name, r.installationID, r.Version, r.Exec, r.ProtocolVersion)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%s installation changed", r.Name)
	}
	return nil
}

func (s *Store) beginSupervisedRemoval(r Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changeSupervisedOwner(tx, "UPDATE modules SET enabled=0 WHERE "+supervisedOwner, r); err != nil {
		return err
	}
	if err := s.setDisabled(tx, r.Name, true); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO module_tombstones(name,removed_at) VALUES(?,?)
 ON CONFLICT(name) DO NOTHING`, r.Name, store.FormatTime(s.clock())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) finishSupervisedRemoval(r Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changeSupervisedOwner(tx, `DELETE FROM modules WHERE enabled=0 AND EXISTS
 (SELECT 1 FROM module_tombstones WHERE name=modules.name) AND `+supervisedOwner, r); err != nil {
		return err
	}
	if bundled.OwnsRegistrations(r.Name) {
		if _, err := tx.Exec(`DELETE FROM module_agent_references WHERE module=?;
 DELETE FROM module_agent_reference_versions WHERE module=?`, r.Name, r.Name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func checkNoSupervisedOwner(q interface{ QueryRow(string, ...any) *sql.Row }, name string) error {
	var found bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM modules WHERE name=?)
 OR (? AND (EXISTS(SELECT 1 FROM module_agent_references WHERE module=?)
 OR EXISTS(SELECT 1 FROM module_agent_reference_versions WHERE module=?)))`, name, bundled.OwnsRegistrations(name), name, name).Scan(&found)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("%s ownership evidence remains", name)
	}
	return nil
}

func (s *Store) checkNoRegistrations(name string) error {
	var found bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM mail_addresses WHERE module=?)
 OR EXISTS(SELECT 1 FROM mail_address_cursors WHERE module=?)
 OR EXISTS(SELECT 1 FROM ai_limits WHERE module=?)`, name, name, name).Scan(&found)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("%s registrations remain without an installation", name)
	}
	return nil
}
