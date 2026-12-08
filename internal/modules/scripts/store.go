package scripts

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const seqWidth = 9

type dbtx interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type Store struct {
	db    *sql.DB
	clock func() time.Time
}

// OpenStore opens the module database at path and applies its migrations. A
// nil clock means time.Now.
func OpenStore(path string, clock func() time.Time) (*Store, error) {
	db, err := modkit.OpenDB(path, migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: db, clock: clock}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB returns the database handle, for the snapshot hook.
func (s *Store) DB() *sql.DB { return s.db }

// Meta returns the value of a meta key and whether it is set.
func (s *Store) Meta(key string) (string, bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

// SetMeta sets a meta key.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) CreateOnce(agent string, in CreateOnce) (Definition, Run, error) {
	if err := validateCommon(in.Name, in.Description, in.Command); err != nil {
		return Definition{}, Run{}, err
	}
	return s.create(agent, in.Name, in.Description, in.Command, ModeOnce, 0)
}

func (s *Store) CreateSchedule(agent string, in CreateSchedule) (Definition, Run, error) {
	if err := validateCommon(in.Name, in.Description, in.Command); err != nil {
		return Definition{}, Run{}, err
	}
	if in.IntervalSeconds <= 0 {
		return Definition{}, Run{}, fmt.Errorf("%w: recurring interval must be positive", ErrInvalid)
	}
	command := in.Command
	if in.QuietExit != nil {
		if *in.QuietExit < 0 || *in.QuietExit > 255 {
			return Definition{}, Run{}, fmt.Errorf("%w: quiet exit must be between 0 and 255", ErrInvalid)
		}
		if *in.QuietExit != scriptproto.QuietExit {
			command = scriptproto.LegacyQuietCommand(command, *in.QuietExit)
		}
	}
	return s.create(agent, in.Name, in.Description, command, ModeEvery, in.IntervalSeconds)
}

func validateCommon(name, description, command string) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(description) == "" || strings.TrimSpace(command) == "" {
		return fmt.Errorf("%w: name, description, and command are required", ErrInvalid)
	}
	return nil
}

func (s *Store) create(agent, name, description, command, mode string, interval int) (Definition, Run, error) {
	now := modkit.FormatTime(s.clock())
	tx, err := s.db.Begin()
	if err != nil {
		return Definition{}, Run{}, err
	}
	defer tx.Rollback()
	scriptID, err := nextID(tx, "scripts", "scr-"+agent+"-", agent, now)
	if err != nil {
		return Definition{}, Run{}, err
	}
	runID, err := nextID(tx, "script_runs", "srun-"+agent+"-", agent, now)
	if err != nil {
		return Definition{}, Run{}, err
	}
	definition := Definition{ID: scriptID, Agent: agent, Name: name, Description: description, Command: command, Mode: mode, IntervalSeconds: interval, State: StateActive, CreatedAt: now}
	run := Run{ID: runID, ScriptID: scriptID, Agent: agent, Status: RunPending, CreatedAt: now}
	if _, err := tx.Exec(`INSERT INTO scripts(id,agent,name,description,command,mode,interval_seconds,state,created_at,next_run_at) VALUES(?,?,?,?,?,?,?,?,?,NULL)`,
		definition.ID, definition.Agent, definition.Name, definition.Description, definition.Command, definition.Mode, nullInterval(interval), definition.State, definition.CreatedAt); err != nil {
		return Definition{}, Run{}, err
	}
	if err := insertRun(tx, run); err != nil {
		return Definition{}, Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return Definition{}, Run{}, err
	}
	definition.LatestRun = &run
	return definition, run, nil
}

func nullInterval(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func nextID(x dbtx, table, prefix, agent, at string) (string, error) {
	timestamp := at
	if parsed, err := parseInputTime(at); err == nil {
		timestamp = parsed.Format("20060102150405")
	}
	fullPrefix := prefix + timestamp + "-"
	query := fmt.Sprintf(`SELECT COALESCE(MAX(CAST(substr(id, ?) AS INTEGER)), 0) FROM %s WHERE agent=? AND substr(id,1,?)=?`, table)
	var maxSeq int64
	if err := x.QueryRow(query, len(fullPrefix)+1, agent, len(fullPrefix), fullPrefix).Scan(&maxSeq); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%0*d", fullPrefix, seqWidth, maxSeq+1), nil
}

func insertRun(x dbtx, run Run) error {
	_, err := x.Exec(`INSERT INTO script_runs(id,script_id,agent,status,cancel_requested,pid,exit_code,created_at,started_at,finished_at,log_path) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		run.ID, run.ScriptID, run.Agent, run.Status, run.CancelRequested, run.PID, run.ExitCode, run.CreatedAt, nullable(run.StartedAt), nullable(run.FinishedAt), run.LogPath)
	return err
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

const selectDefinition = `SELECT id,agent,name,description,command,mode,COALESCE(interval_seconds,0),state,created_at,COALESCE(next_run_at,'') FROM scripts`
const selectRun = `SELECT id,script_id,agent,status,cancel_requested,pid,exit_code,created_at,COALESCE(started_at,''),COALESCE(finished_at,''),log_path FROM script_runs`

func scanDefinition(row interface{ Scan(...any) error }) (Definition, error) {
	var definition Definition
	err := row.Scan(&definition.ID, &definition.Agent, &definition.Name, &definition.Description, &definition.Command, &definition.Mode, &definition.IntervalSeconds, &definition.State, &definition.CreatedAt, &definition.NextRunAt)
	return definition, err
}

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var run Run
	err := row.Scan(&run.ID, &run.ScriptID, &run.Agent, &run.Status, &run.CancelRequested, &run.PID, &run.ExitCode, &run.CreatedAt, &run.StartedAt, &run.FinishedAt, &run.LogPath)
	return run, err
}

func (s *Store) GetDefinition(agent, id string) (Definition, error) {
	definition, err := scanDefinition(s.db.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Definition{}, ErrNotFound
	}
	if err != nil {
		return Definition{}, err
	}
	latest, err := scanRun(s.db.QueryRow(selectRun+` WHERE agent=? AND script_id=? ORDER BY created_at DESC,id DESC LIMIT 1`, agent, id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Definition{}, err
	}
	if err == nil {
		definition.LatestRun = &latest
	}
	return definition, nil
}

func (s *Store) GetRun(agent, id string) (Run, error) {
	run, err := scanRun(s.db.QueryRow(selectRun+` WHERE agent=? AND id=?`, agent, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return run, err
}

func (s *Store) ListDefinitions(agent string) ([]Definition, error) {
	rows, err := s.db.Query(selectDefinition+` WHERE agent=? ORDER BY created_at DESC,id DESC`, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var definitions []Definition
	for rows.Next() {
		definition, err := scanDefinition(rows)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range definitions {
		latest, err := scanRun(s.db.QueryRow(selectRun+` WHERE agent=? AND script_id=? ORDER BY created_at DESC,id DESC LIMIT 1`, agent, definitions[i].ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			definitions[i].LatestRun = &latest
		}
	}
	return definitions, nil
}

func (s *Store) ListRuns(agent, scriptID string) ([]Run, error) {
	if _, err := s.GetDefinition(agent, scriptID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(selectRun+` WHERE agent=? AND script_id=? ORDER BY created_at DESC,id DESC`, agent, scriptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// storedTime converts a caller-supplied RFC 3339 time to the stored format
// so text comparisons and ordering on the column follow time order.
func storedTime(v string) string {
	normalized, _ := normalizeTimeValue(v)
	return normalized
}

func (s *Store) ClaimRun(agent, runID, startedAt, logPath string) (bool, error) {
	startedAt = storedTime(startedAt)
	result, err := s.db.Exec(`UPDATE script_runs SET status=?,started_at=?,log_path=? WHERE agent=? AND id=? AND status=?`, RunRunning, startedAt, logPath, agent, runID, RunPending)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) SetRunPID(agent, runID string, pid int) (bool, error) {
	result, err := s.db.Exec(`UPDATE script_runs SET pid=? WHERE agent=? AND id=? AND status=?`, pid, agent, runID, RunRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) RequestRunCancellation(agent, runID string) (Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	run, err := scanRun(tx.QueryRow(selectRun+` WHERE agent=? AND id=?`, agent, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if run.Status == RunCancelled || run.CancelRequested {
		return run, nil
	}
	if run.Status != RunRunning {
		return Run{}, ErrConflict
	}
	if _, err := tx.Exec(`UPDATE script_runs SET cancel_requested=1 WHERE agent=? AND id=? AND status=?`, agent, runID, RunRunning); err != nil {
		return Run{}, err
	}
	run.CancelRequested = true
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return run, nil
}

func (s *Store) CompleteRun(agent, runID string, completion Completion) (Run, error) {
	if !terminalStatus(completion.Status) {
		return Run{}, fmt.Errorf("invalid terminal run status %q", completion.Status)
	}
	if completion.FinishedAt == "" {
		completion.FinishedAt = modkit.FormatTime(s.clock())
	}
	completion.FinishedAt = storedTime(completion.FinishedAt)
	tx, err := s.db.Begin()
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	run, err := scanRun(tx.QueryRow(selectRun+` WHERE agent=? AND id=?`, agent, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if run.Status != RunPending && run.Status != RunRunning {
		return Run{}, ErrConflict
	}
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, run.ScriptID))
	if err != nil {
		return Run{}, err
	}
	result, err := tx.Exec(`UPDATE script_runs SET status=?,cancel_requested=0,pid=NULL,exit_code=?,finished_at=?,log_path=? WHERE agent=? AND id=? AND status IN (?,?)`,
		completion.Status, completion.ExitCode, completion.FinishedAt, completion.LogPath, agent, runID, RunPending, RunRunning)
	if err != nil {
		return Run{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return Run{}, err
		}
		return Run{}, ErrConflict
	}
	// QuietExit is the only quiet result, and only for a recurring script: a
	// one-shot run always reports. A recurring script keeps its schedule only
	// while it stays quiet. Any published result stops it, so the agent is
	// notified once and resumes it deliberately with Rerun.
	quiet := definition.Mode == ModeEvery && completion.ExitCode != nil && *completion.ExitCode == scriptproto.QuietExit
	state := StateCompleted
	var nextRun any
	if definition.Mode == ModeEvery && definition.State == StateActive && quiet {
		state = StateActive
		finished, err := parseStoredTime(completion.FinishedAt)
		if err != nil {
			return Run{}, err
		}
		nextRun = modkit.FormatTime(finished.Add(time.Duration(definition.IntervalSeconds) * time.Second))
	} else if definition.State == StateCancelled {
		state = StateCancelled
	}
	if _, err := tx.Exec(`UPDATE scripts SET state=?,next_run_at=? WHERE agent=? AND id=?`, state, nextRun, agent, definition.ID); err != nil {
		return Run{}, err
	}
	run.Status = completion.Status
	run.CancelRequested = false
	run.PID = nil
	run.ExitCode = completion.ExitCode
	run.FinishedAt = completion.FinishedAt
	run.LogPath = completion.LogPath
	if !quiet {
		payload, err := json.Marshal(ResultPayload{ScriptID: definition.ID, RunID: run.ID, Name: definition.Name, Mode: definition.Mode, Status: run.Status, ExitCode: run.ExitCode, LogPath: run.LogPath})
		if err != nil {
			return Run{}, err
		}
		key := "script-result:" + run.ID
		if _, err := tx.Exec(`INSERT INTO script_result_outbox(idempotency_key,script_id,run_id,agent,payload,next_attempt_at) VALUES(?,?,?,?,?,?)`, key, definition.ID, run.ID, agent, string(payload), completion.FinishedAt); err != nil {
			return Run{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return run, nil
}

func terminalStatus(status string) bool {
	switch status {
	case RunSucceeded, RunFailed, RunCancelled, RunTimedOut, RunInterrupted:
		return true
	default:
		return false
	}
}

func (s *Store) Rerun(agent, scriptID string) (Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, scriptID))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if definition.Mode != ModeOnce && definition.Mode != ModeEvery {
		return Run{}, ErrMode
	}
	if definition.Mode == ModeOnce && definition.State == StateActive {
		return Run{}, ErrActive
	}
	if definition.State == StateCancelled {
		return Run{}, ErrConflict
	}
	run, err := s.newPendingRun(tx, definition)
	if err != nil {
		if isUniqueViolation(err) {
			return Run{}, ErrConflict
		}
		return Run{}, err
	}
	if _, err := tx.Exec(`UPDATE scripts SET state=?,next_run_at=NULL WHERE agent=? AND id=?`, StateActive, agent, scriptID); err != nil {
		return Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return run, nil
}

func (s *Store) ScheduleNext(agent, scriptID string) (Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, scriptID))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if definition.Mode != ModeEvery {
		return Run{}, ErrMode
	}
	if definition.State != StateActive {
		return Run{}, ErrConflict
	}
	run, err := s.newPendingRun(tx, definition)
	if err != nil {
		if isUniqueViolation(err) {
			return Run{}, ErrConflict
		}
		return Run{}, err
	}
	if _, err := tx.Exec(`UPDATE scripts SET next_run_at=NULL WHERE agent=? AND id=?`, agent, scriptID); err != nil {
		return Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return run, nil
}

func (s *Store) newPendingRun(tx *sql.Tx, definition Definition) (Run, error) {
	now := modkit.FormatTime(s.clock())
	runID, err := nextID(tx, "script_runs", "srun-"+definition.Agent+"-", definition.Agent, now)
	if err != nil {
		return Run{}, err
	}
	run := Run{ID: runID, ScriptID: definition.ID, Agent: definition.Agent, Status: RunPending, CreatedAt: now}
	if err := insertRun(tx, run); err != nil {
		return Run{}, err
	}
	return run, nil
}

func (s *Store) DueDefinitions(at string) ([]Definition, error) {
	rows, err := s.db.Query(selectDefinition+` WHERE mode=? AND state=? AND next_run_at IS NOT NULL AND next_run_at<=? ORDER BY next_run_at,id`, ModeEvery, StateActive, storedTime(at))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var definitions []Definition
	for rows.Next() {
		definition, err := scanDefinition(rows)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	return definitions, rows.Err()
}

func (s *Store) PendingRuns() ([]Run, error) {
	rows, err := s.db.Query(selectRun+` WHERE status=? ORDER BY created_at,id`, RunPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (s *Store) CancelDefinition(agent, scriptID, at string) error {
	at = storedTime(at)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, scriptID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if definition.State == StateCancelled {
		return nil
	}
	result, err := tx.Exec(`UPDATE scripts SET state=?,next_run_at=NULL WHERE agent=? AND id=? AND state<>?`, StateCancelled, agent, scriptID, StateCancelled)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	rows, err := tx.Query(selectRun+` WHERE agent=? AND script_id=? AND status=?`, agent, scriptID, RunPending)
	if err != nil {
		return err
	}
	var active []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return err
		}
		active = append(active, run)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE script_runs SET status=?,pid=NULL,finished_at=? WHERE agent=? AND script_id=? AND status=?`, RunCancelled, at, agent, scriptID, RunPending); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE script_runs SET cancel_requested=1 WHERE agent=? AND script_id=? AND status=?`, agent, scriptID, RunRunning); err != nil {
		return err
	}
	for _, run := range active {
		run.Status, run.PID, run.FinishedAt = RunCancelled, nil, at
		if err := enqueueResult(tx, definition, run, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CancelRun(agent, runID, at string) error {
	at = storedTime(at)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanRun(tx.QueryRow(selectRun+` WHERE agent=? AND id=?`, agent, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if run.Status == RunCancelled {
		return nil
	}
	if run.Status != RunPending && run.Status != RunRunning {
		return ErrConflict
	}
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, run.ScriptID))
	if err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE script_runs SET status=?,cancel_requested=0,pid=NULL,finished_at=? WHERE agent=? AND id=? AND status IN (?,?)`, RunCancelled, at, agent, runID, RunPending, RunRunning)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	// The cancelled run publishes a result, which stops a recurring definition
	// exactly as a completed run does. A cancelled definition is already
	// durable and prevents future attempts.
	if definition.State != StateCancelled {
		if _, err := tx.Exec(`UPDATE scripts SET state=?,next_run_at=NULL WHERE agent=? AND id=?`, StateCompleted, agent, definition.ID); err != nil {
			return err
		}
	}
	run.Status, run.CancelRequested, run.PID, run.FinishedAt = RunCancelled, false, nil, at
	if err := enqueueResult(tx, definition, run, at); err != nil {
		return err
	}
	return tx.Commit()
}

func enqueueResult(tx *sql.Tx, definition Definition, run Run, at string) error {
	payload, err := json.Marshal(ResultPayload{ScriptID: definition.ID, RunID: run.ID, Name: definition.Name, Mode: definition.Mode, Status: run.Status, ExitCode: run.ExitCode, LogPath: run.LogPath})
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO script_result_outbox(idempotency_key,script_id,run_id,agent,payload,next_attempt_at) VALUES(?,?,?,?,?,?)`, "script-result:"+run.ID, definition.ID, run.ID, run.Agent, string(payload), at)
	return err
}

func (s *Store) RemoveDefinition(agent, scriptID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, agent, scriptID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if definition.State == StateActive {
		return ErrActive
	}
	var activeRuns int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM script_runs WHERE agent=? AND script_id=? AND status IN (?,?)`, agent, scriptID, RunPending, RunRunning).Scan(&activeRuns); err != nil {
		return err
	}
	if activeRuns != 0 {
		return ErrActive
	}
	result, err := tx.Exec(`DELETE FROM scripts WHERE agent=? AND id=?`, agent, scriptID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// RunningRuns returns every run in status running, oldest first.
func (s *Store) RunningRuns() ([]Run, error) {
	return queryRunningRuns(s.db)
}

func queryRunningRuns(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([]Run, error) {
	rows, err := q.Query(selectRun+` WHERE status=? ORDER BY id`, RunRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// RecoverRunning ends every running run that keep does not claim, as
// interrupted or, after a cancellation request, as cancelled. A nil keep
// claims none. A kept run is one the daemon still watches after a restart.
func (s *Store) RecoverRunning(keep func(Run) bool) error {
	now := modkit.FormatTime(s.clock())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	runs, err := queryRunningRuns(tx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if keep != nil && keep(run) {
			continue
		}
		definition, err := scanDefinition(tx.QueryRow(selectDefinition+` WHERE agent=? AND id=?`, run.Agent, run.ScriptID))
		if err != nil {
			return err
		}
		terminal := RunInterrupted
		if run.CancelRequested {
			terminal = RunCancelled
		}
		if _, err := tx.Exec(`UPDATE script_runs SET status=?,cancel_requested=0,pid=NULL,finished_at=? WHERE id=? AND status=?`, terminal, now, run.ID, RunRunning); err != nil {
			return err
		}
		// Recovery publishes a result for the interrupted attempt, so a
		// recurring definition stops here too and waits for Rerun.
		state := StateCompleted
		if definition.State == StateCancelled {
			state = StateCancelled
		}
		if _, err := tx.Exec(`UPDATE scripts SET state=?,next_run_at=NULL WHERE id=?`, state, definition.ID); err != nil {
			return err
		}
		payload, err := json.Marshal(ResultPayload{ScriptID: definition.ID, RunID: run.ID, Name: definition.Name, Mode: definition.Mode, Status: terminal, LogPath: run.LogPath})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO script_result_outbox(idempotency_key,script_id,run_id,agent,payload,next_attempt_at) VALUES(?,?,?,?,?,?)`, "script-result:"+run.ID, definition.ID, run.ID, run.Agent, string(payload), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// OutboxRow is one unpublished script result.
type OutboxRow struct {
	IdempotencyKey string
	RunID          string
	Agent          string
	Payload        string
	Attempts       int
}

// DueResults returns at most limit unpublished results whose next attempt is
// at or before at, oldest attempt first, in the order the outbox index keeps.
func (s *Store) DueResults(ctx context.Context, at time.Time, limit int) ([]OutboxRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT idempotency_key,run_id,agent,payload,attempts
		FROM script_result_outbox
		WHERE published_at='' AND next_attempt_at<=?
		ORDER BY next_attempt_at,idempotency_key
		LIMIT ?`, modkit.FormatTime(at), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var due []OutboxRow
	for rows.Next() {
		var row OutboxRow
		if err := rows.Scan(&row.IdempotencyKey, &row.RunID, &row.Agent, &row.Payload, &row.Attempts); err != nil {
			return nil, err
		}
		due = append(due, row)
	}
	return due, rows.Err()
}

// MarkResultFailed records a failed send of an unpublished result: its
// attempt count, the time of its next attempt and the error.
func (s *Store) MarkResultFailed(ctx context.Context, key string, attempts int, next time.Time, lastError string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE script_result_outbox SET attempts=?,next_attempt_at=?,last_error=? WHERE idempotency_key=? AND published_at=''`, attempts, modkit.FormatTime(next), lastError, key)
	return err
}

// MarkResultPublished records the send of an unpublished result: one more
// attempt, the time it was published and the letter reference.
func (s *Store) MarkResultPublished(ctx context.Context, key string, at time.Time, messageID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE script_result_outbox SET attempts=attempts+1,published_at=?,message_id=?,last_error='' WHERE idempotency_key=? AND published_at=''`, modkit.FormatTime(at), messageID, key)
	return err
}

// inputLayout is RFC 3339 with an optional fraction and any offset.
const inputLayout = time.RFC3339Nano

// parseInputTime reads any RFC 3339 value and returns it in UTC (a local copy
// of store.ParseInputTime).
func parseInputTime(s string) (time.Time, error) {
	t, err := time.Parse(inputLayout, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// parseStoredTime reads a time in the stored format only (a local copy of
// store.ParseTime).
func parseStoredTime(s string) (time.Time, error) {
	t, err := time.Parse(storedLayout, s)
	if err != nil || len(s) != len(storedLayout) {
		return time.Time{}, fmt.Errorf("time is not in the stored format: %q", s)
	}
	return t.UTC(), nil
}

// storedLayout is the stored time format; modkit.FormatTime writes it.
const storedLayout = "2006-01-02T15:04:05.000000000Z"

// normalizeTimeValue rewrites any RFC 3339 value to the stored format. The
// empty string stays empty; a value that is not a time is returned unchanged
// with false (a local copy of store.NormalizeTimeValue).
func normalizeTimeValue(v string) (string, bool) {
	if v == "" {
		return "", true
	}
	t, err := parseInputTime(v)
	if err != nil {
		return v, false
	}
	return modkit.FormatTime(t), true
}

// isUniqueViolation reports whether err is a SQLite UNIQUE or PRIMARY KEY
// failure (a local copy of store.IsUniqueViolation).
func isUniqueViolation(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code()
	return code == sqlite3.SQLITE_CONSTRAINT_UNIQUE || code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
}
