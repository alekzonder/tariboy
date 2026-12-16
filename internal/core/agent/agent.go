// Package agent owns the agents/iterations/secrets tables and their types.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ValidateCwd checks a fully-resolved agent working directory. Empty is allowed
// (the agent falls back to its workdir). A non-empty value must be an absolute
// path to an existing directory; expansion of $CWD/$HOME/~ is the caller's job.
// It returns a plain error; callers in the command layer wrap it as a bad_cwd
// UserError (this package cannot import internal/core/api without an import cycle).
func ValidateCwd(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("cwd must be an absolute path: %s", path)
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("cwd is not an existing directory: %s", path)
	}
	return nil
}

var ErrNotFound = errors.New("not found")

// ErrProjectionConflict rejects a write against an older Goal configuration.
var ErrProjectionConflict = errors.New("projection_conflict")

// ErrGoalDisabled rejects a non-empty Goal projection while Goal is disabled.
var ErrGoalDisabled = errors.New("goal_disabled")

var ErrInvalidGoalWaitCustomerTimeout = errors.New("invalid_goal_wait_customer_timeout")

// ErrTimeoutNotExtendable means an iteration is not the live, unexpired,
// extendable timeout snapshot. Callers map it to a conflict rather than
// treating it as a database failure.
var ErrTimeoutNotExtendable = errors.New("iteration timeout is not extendable")

// ErrNoIterationTimeout means the iteration deliberately has no positive soft
// timeout snapshot. It is distinct from an old/null row, which is not safely
// extendable either.
var ErrNoIterationTimeout = errors.New("iteration has no soft timeout")

// IdleStopPrefix is the leading token of the reason string SetIdleStopped
// records in status_message when the idle-autostop threshold trips. It is the
// single source of that literal: the loop composes the reason from it,
// StartResetIdle matches on it, and HaltReason tests for it — so an
// agent-authored status line is never mistaken for a halt reason.
const IdleStopPrefix = "idle_limit"

type Agent struct {
	Name        string
	ImageRef    string
	ImageDigest string
	CreatedAt   string
	ErrorReason string // non-empty when the loop is halted abnormally
	Cwd         string
	HarnessType string
	Model       string
	Effort      string
	Interactive bool
	GoalEnabled bool
	// GoalWaitCustomerTimeoutS is the grace period before a customer-waiting
	// task stops owning this agent's goal. CurrentGoalTaskKey is daemon-owned.
	GoalWaitCustomerTimeoutS int
	GoalDeliveryCooldownS    int
	LastGoalDeliveryAt       string
	CurrentGoalTaskKey       string
	GoalConfigRevision       uint64
	// Enabled is the agent's one on/off switch. When false the agent is fully
	// inert (no loop iterations, channels, interactive session, or boot
	// reconcile). Owned by Update.
	Enabled          bool
	IntervalS        int
	TimeoutS         int
	HardTimeoutS     int
	OnTimeout        string // restart | stop
	OnError          string // restart | stop
	UserPrompt       string
	Env              map[string]string
	Plugins          []string
	MessagesBatch    int
	MessagesMaxQueue int
	Group            string
	// StatusMessage is the agent-authored "what I'm doing now" line, written via
	// Store.SetStatus (daemon is the single writer, like ErrorReason). Distinct
	// from the computed live state. StatusUpdated is its stored-format timestamp.
	StatusMessage string
	StatusUpdated string
	// Alias is a user-set friendly display name; Notes is user scratch text.
	// Both owned by SetAlias/SetNotes (Update never touches them).
	Alias string
	Notes string
	// Color is a user-set accent hex ("#4f8cff") used to tint the agent header.
	// Owned by SetColor (Update never touches it, mirroring Alias/Notes).
	Color string
	// MaxIdleIterations is the idle-autostop threshold: the loop stops after this
	// many consecutive self-declared idle iterations. 0 means never auto-stop on
	// idle. The setter/reconcile arrive in later idle-autostop tasks; for now the
	// column is loaded read-only.
	MaxIdleIterations int
	AIStallTimeoutS   int
	// ScheduleRRule is the normalized RFC 5545 DTSTART + RRULE that starts loop
	// iterations at whole minutes; empty means no schedule. Owned by
	// SetSchedule (Update never touches it).
	ScheduleRRule string
	// MailInstantSenders is the agents that may send this agent an instant
	// letter; nil means not set (the lead of its group may). Owned by
	// SetMailInstantSenders (Update never touches it).
	MailInstantSenders []string

	// Local identity travels with the settings snapshot only to modules.
	incarnation string
	eventAfter  int64
}

// IterationStatus is the recorded outcome of an iteration; the stored column
// holds the same string.
type IterationStatus string

// The statuses of an iteration.
const (
	IterationRunning      IterationStatus = "running"
	IterationDone         IterationStatus = "done"
	IterationNoIAmDone    IterationStatus = "no_i_am_done"
	IterationHarnessError IterationStatus = "harness_error"
	IterationTimeout      IterationStatus = "timeout"
	IterationKilled       IterationStatus = "killed"
	IterationFailed       IterationStatus = "failed"
)

type Iteration struct {
	ID        string
	Agent     string
	Trigger   string          // interval | schedule | message | manual
	Status    IterationStatus // running | done | no_i_am_done | harness_error | timeout | killed | failed
	StartedAt string
	EndedAt   string
	ExitCode  *int
	DoneFlag  bool
	// Productive is false only when the agent self-declared this iteration idle
	// via `i-am-done --idle`; a plain done and a no_i_am_done pass leave it true.
	// Owned by SetIterationDone alongside DoneFlag.
	Productive bool
	PromptPath string
	CPUMs      *int
	MemPeakKB  *int
	// Timeout fields are nullable for rows written before timeout snapshots were
	// introduced. A positive TimeoutPeriodS always has both deadlines.
	TimeoutPeriodS       *int
	TimeoutDeadline      *string
	HardTimeoutDeadline  *string
	TimeoutExtensions    int
	TimeoutTriggeredAt   *string
	ImageRef             string
	ImageVersion         string
	ImageDigest          string
	PromptTemplateSHA256 string
	LastAIRequestAt      string
}

type ImageAssignment struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	Error  string `json:"error"`
}

func (s *Store) SetPendingImage(name, ref, digest string) error {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_ref=?,pending_image_digest=?,pending_image_error='' WHERE name=?`, ref, digest, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetPendingImageIfEmpty records an automatic pending assignment without
// replacing an operator or controlled assignment that already exists.
func (s *Store) SetPendingImageIfEmpty(name, ref, digest string) (bool, error) {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_ref=?,pending_image_digest=?,pending_image_error='' WHERE name=? AND pending_image_ref='' AND pending_image_digest=''`, ref, digest, name)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 {
		return true, nil
	}
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE name=?)`, name).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}
	return false, nil
}

// SetPendingImageErrorIfEmpty records a retryable discovery error without
// replacing a pending operator or controlled assignment.
func (s *Store) SetPendingImageErrorIfEmpty(name, message string) (bool, error) {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_error=? WHERE name=? AND pending_image_ref='' AND pending_image_digest=''`, message, name)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 {
		return true, nil
	}
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE name=?)`, name).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}
	return false, nil
}

// ClearPendingImageErrorIfEmpty removes a retryable discovery error without
// changing a pending operator or controlled assignment.
func (s *Store) ClearPendingImageErrorIfEmpty(name string) (bool, error) {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_error='' WHERE name=? AND pending_image_ref='' AND pending_image_digest=''`, name)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 {
		return true, nil
	}
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE name=?)`, name).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}
	return false, nil
}
func (s *Store) SetPendingImageError(name, message string) error {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_error=? WHERE name=?`, message, name)
	if err != nil {
		return err
	}
	return affected(res)
}
func (s *Store) SetPendingImageErrorIf(name, ref, digest, message string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE agents SET pending_image_error=? WHERE name=? AND pending_image_ref=? AND pending_image_digest=?`, message, name, ref, digest)
	if err != nil {
		return err
	}
	if err := affected(res); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) ClearPendingImage(name string) error {
	res, err := s.db.Exec(`UPDATE agents SET pending_image_ref='',pending_image_digest='',pending_image_error='' WHERE name=?`, name)
	if err != nil {
		return err
	}
	return affected(res)
}
func (s *Store) PendingImage(name string) (ImageAssignment, error) {
	var out ImageAssignment
	err := s.db.QueryRow(`SELECT pending_image_ref,pending_image_digest,pending_image_error FROM agents WHERE name=?`, name).Scan(&out.Ref, &out.Digest, &out.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return ImageAssignment{}, ErrNotFound
	}
	return out, err
}
func (s *Store) PromotePendingImage(name string) error {
	current, err := s.Get(name)
	if err != nil {
		return err
	}
	pending, err := s.PendingImage(name)
	if err != nil {
		return err
	}
	return s.PromotePendingImageWithPlugins(name, pending.Ref, pending.Digest, current.Plugins)
}

func (s *Store) PromotePendingImageWithPlugins(name, expectedRef, expectedDigest string, plugins []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if expectedRef == "" {
		return errors.New("no pending image")
	}
	encoded, err := json.Marshal(plugins)
	if err != nil {
		return err
	}
	if plugins == nil {
		encoded = []byte("[]")
	}
	res, err := tx.Exec(`UPDATE agents SET image_ref=?,image_digest=?,plugins=?,pending_image_ref='',pending_image_digest='',pending_image_error='' WHERE name=? AND pending_image_ref=? AND pending_image_digest=?`, expectedRef, expectedDigest, string(encoded), name, expectedRef, expectedDigest)
	if err != nil {
		return err
	}
	if err := affected(res); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) SnapshotIterationImage(iterationID, ref, version, digest, templateSHA string) error {
	res, err := s.db.Exec(`UPDATE iterations SET image_ref=?,image_version=?,image_digest=?,prompt_template_sha256=? WHERE id=?`, ref, version, digest, templateSHA, iterationID)
	if err != nil {
		return err
	}
	return affected(res)
}

// Store reads and writes agents through the writer connection; List, which
// the UI polls, reads through the read-only pool.
type Store struct {
	db, read *sql.DB
	// now stamps the events written with a state change.
	now func() time.Time
	// hook is called after each commit that appended an event.
	hook func()
}

func NewStore(s *store.Store) *Store {
	return &Store{db: s.DB, read: s.Reader(), now: time.Now}
}

// SetEventHook sets the function called after each commit that appended an
// event to the module event log; the daemon wires the log's Notify. Call it
// before the store is shared between goroutines.
func (s *Store) SetEventHook(f func()) { s.hook = f }

func (s *Store) appended() {
	if s.hook != nil {
		s.hook()
	}
}

// appendRemoved writes agent.removed for the agent in tx.
func (s *Store) appendRemoved(tx *sql.Tx, name, mode string) error {
	return modevents.AppendTx(tx, modproto.EventAgentRemoved, name,
		map[string]any{"name": name, "mode": mode}, s.now())
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) Create(a Agent) error {
	// Defense in depth: reject a traversing/malformed name here so no code path
	// can persist (or, via the caller's provisioning, materialise on disk) an
	// agent whose name escapes AgentsDir. Callers validate earlier too.
	if !ValidName(a.Name) {
		return fmt.Errorf("%w %q: must match ^[a-z0-9][a-z0-9_-]*$", ErrInvalidName, a.Name)
	}
	env, err := json.Marshal(a.Env)
	if err != nil {
		return err
	}
	if a.Env == nil {
		env = []byte("{}")
	}
	plugins, err := json.Marshal(a.Plugins)
	if err != nil {
		return err
	}
	if a.Plugins == nil {
		plugins = []byte("[]")
	}
	if a.MessagesBatch == 0 {
		a.MessagesBatch = 10
	}
	if a.MessagesMaxQueue == 0 {
		a.MessagesMaxQueue = 100
	}
	if a.GoalWaitCustomerTimeoutS == 0 {
		a.GoalEnabled = true
		a.GoalWaitCustomerTimeoutS = 300
	}
	if a.GoalWaitCustomerTimeoutS < 1 {
		return ErrInvalidGoalWaitCustomerTimeout
	}
	if a.GoalDeliveryCooldownS == 0 {
		a.GoalDeliveryCooldownS = 60
	}
	if a.AIStallTimeoutS == 0 {
		a.AIStallTimeoutS = 1800
	}
	if a.GoalDeliveryCooldownS < 1 {
		return ErrInvalidGoalWaitCustomerTimeout
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO agents
		(name, image_ref, image_digest, error_reason, cwd, harness_type, model, effort,
		 interactive, enabled, interval_s, timeout_s, hard_timeout_s,
		 on_timeout, on_error, user_prompt, env, plugins, messages_batch, messages_max_queue, "group", alias, notes, color,
			 max_idle_iterations, goal_enabled, goal_wait_customer_timeout_s, goal_delivery_cooldown_s, ai_stall_timeout_s, current_goal_task_key,
			 mail_instant_senders)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'',?)`,
		a.Name, a.ImageRef, a.ImageDigest, a.ErrorReason, a.Cwd, a.HarnessType, a.Model, a.Effort,
		b2i(a.Interactive), b2i(a.Enabled), a.IntervalS, a.TimeoutS, a.HardTimeoutS,
		a.OnTimeout, a.OnError, a.UserPrompt, string(env), string(plugins),
		a.MessagesBatch, a.MessagesMaxQueue, a.Group, a.Alias, a.Notes, a.Color, a.MaxIdleIterations,
		b2i(a.GoalEnabled), a.GoalWaitCustomerTimeoutS, a.GoalDeliveryCooldownS, a.AIStallTimeoutS,
		instantSendersValue(a.MailInstantSenders))
	if err != nil {
		return err
	}
	if err := modevents.AppendTx(tx, modproto.EventAgentCreated, a.Name, map[string]any{"name": a.Name}, s.now()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appended()
	return nil
}

// SetMailInstantSenders sets the agents that may send name an instant letter;
// nil resets the setting to not set.
func (s *Store) SetMailInstantSenders(name string, senders []string) error {
	res, err := s.db.Exec(`UPDATE agents SET mail_instant_senders=? WHERE name=?`, instantSendersValue(senders), name)
	if err != nil {
		return err
	}
	return affected(res)
}

// instantSendersValue is the stored form: NULL for nil, a JSON array otherwise.
func instantSendersValue(senders []string) any {
	if senders == nil {
		return nil
	}
	b, _ := json.Marshal(senders)
	return string(b)
}

// Update writes the agent row in one transaction. A goal_enabled transition
// appends agent.config_changed in that same transaction, so an event-insert
// failure rolls the setting and its revision increment back together.
func (s *Store) Update(a Agent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	appended, err := updateAgentTx(tx, s.now, a)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if appended {
		s.appended()
	}
	return nil
}

// updateAgentTx is the UPDATE of Update inside tx; it reports whether an
// agent.config_changed event was appended.
func updateAgentTx(tx *sql.Tx, now func() time.Time, a Agent) (bool, error) {
	if a.GoalWaitCustomerTimeoutS < 1 || a.GoalDeliveryCooldownS < 1 {
		return false, ErrInvalidGoalWaitCustomerTimeout
	}
	var oldEnabled int
	var oldRevision uint64
	if err := tx.QueryRow(`SELECT goal_enabled, goal_config_revision FROM agents WHERE name=?`, a.Name).
		Scan(&oldEnabled, &oldRevision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, err
	}
	env, _ := json.Marshal(a.Env)
	if a.Env == nil {
		env = []byte("{}")
	}
	plugins, _ := json.Marshal(a.Plugins)
	if a.Plugins == nil {
		plugins = []byte("[]")
	}
	res, err := tx.Exec(`UPDATE agents SET
		cwd=?, harness_type=?, model=?, effort=?,
		interactive=?, enabled=?, interval_s=?, timeout_s=?, hard_timeout_s=?,
		on_timeout=?, on_error=?, user_prompt=?, env=?, plugins=?,
		messages_batch=?, messages_max_queue=?, max_idle_iterations=?,
		goal_enabled=?, goal_wait_customer_timeout_s=?, goal_delivery_cooldown_s=?, ai_stall_timeout_s=?,
		goal_config_revision=goal_config_revision+CASE WHEN goal_enabled<>? THEN 1 ELSE 0 END,
		current_goal_task_key=CASE WHEN ? THEN current_goal_task_key ELSE '' END WHERE name=?`,
		a.Cwd, a.HarnessType, a.Model, a.Effort,
		b2i(a.Interactive), b2i(a.Enabled), a.IntervalS, a.TimeoutS, a.HardTimeoutS,
		a.OnTimeout, a.OnError, a.UserPrompt, string(env), string(plugins),
		a.MessagesBatch, a.MessagesMaxQueue, a.MaxIdleIterations,
		b2i(a.GoalEnabled), a.GoalWaitCustomerTimeoutS, a.GoalDeliveryCooldownS, a.AIStallTimeoutS,
		b2i(a.GoalEnabled), b2i(a.GoalEnabled), a.Name)
	if err != nil {
		return false, err
	}
	if err := affected(res); err != nil {
		return false, err
	}
	if oldEnabled == b2i(a.GoalEnabled) {
		return false, nil
	}
	data := map[string]any{"field": "goal_enabled", "enabled": a.GoalEnabled,
		"goal_config_revision": oldRevision + 1}
	if err := modevents.AppendTx(tx, modproto.EventAgentConfigChanged, a.Name, data, now()); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) SetCurrentGoal(name, key string) error {
	res, err := s.db.Exec(`UPDATE agents SET current_goal_task_key=? WHERE name=? AND goal_enabled=1`, key, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// ProjectAgentField writes a Goal key and delivery time together. Read the
// result or the reason for refusal before another writer can replace the agent.
func (s *Store) ProjectAgentField(name, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	if field != modproto.AgentFieldCurrentGoalTaskKey {
		return modproto.AgentView{}, fmt.Errorf("unknown agent field %q", field)
	}
	if req.LastDeliveryAt != "" {
		if _, err := store.ParseTime(req.LastDeliveryAt); err != nil {
			return modproto.AgentView{}, err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return modproto.AgentView{}, err
	}
	defer tx.Rollback()

	// Even a legacy v1 caller that omits the incarnation needs an identity row.
	res, err := tx.Exec(`UPDATE agents SET current_goal_task_key=?, last_goal_delivery_at=?
		WHERE name=? AND goal_config_revision=? AND (goal_enabled=1 OR ?='')
		AND EXISTS (SELECT 1 FROM agent_identities i
			WHERE i.name=agents.name AND (?='' OR i.incarnation=?))`,
		req.Value, req.LastDeliveryAt, name, req.GoalConfigRevision, req.Value, req.Incarnation, req.Incarnation)
	if err != nil {
		return modproto.AgentView{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return modproto.AgentView{}, err
	}
	a, err := scanAgent(tx.QueryRow(getAgentSQL, name))
	if err != nil {
		return modproto.AgentView{}, err
	}
	if a.GoalConfigRevision != req.GoalConfigRevision || (req.Incarnation != "" && a.incarnation != req.Incarnation) {
		return modproto.AgentView{}, ErrProjectionConflict
	}
	if n != 1 {
		if !a.GoalEnabled && req.Value != "" {
			return modproto.AgentView{}, ErrGoalDisabled
		}
		return modproto.AgentView{}, ErrProjectionConflict
	}
	if err := tx.Commit(); err != nil {
		return modproto.AgentView{}, err
	}
	return a.ModuleView(), nil
}

func (s *Store) SetImageIdentity(name, ref, digest string) error {
	res, err := s.db.Exec(`UPDATE agents SET image_ref=?,image_digest=? WHERE name=?`, ref, digest, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// HaltReason reports why the loop is off, derived purely from the two columns
// that already record it — no database access and no I/O. A stop policy
// (on_error/on_timeout) halt lands in ErrorReason via SetError; an idle-autostop
// lands in StatusMessage via SetIdleStopped, which deliberately leaves
// ErrorReason alone, so both can be populated at once. An error halt wins,
// being the more urgent explanation. A StatusMessage without the idle prefix is
// an agent-authored status line and is never a halt reason.
func (a *Agent) HaltReason() (kind, reason string) {
	switch {
	case a.ErrorReason != "":
		return "error", a.ErrorReason
	case strings.HasPrefix(a.StatusMessage, IdleStopPrefix):
		return IdleStopPrefix, a.StatusMessage
	default:
		return "", ""
	}
}

// ModuleView returns the narrow read-only agent projection served to modules.
func (a Agent) ModuleView() modproto.AgentView {
	haltKind, _ := a.HaltReason()
	return modproto.AgentView{
		Name: a.Name, Enabled: a.Enabled, Group: a.Group, Image: a.ImageRef,
		Incarnation: a.incarnation, EventAfter: a.eventAfter,
		GoalEnabled: a.GoalEnabled, GoalWaitCustomerTimeoutS: a.GoalWaitCustomerTimeoutS,
		GoalDeliveryCooldownS: a.GoalDeliveryCooldownS, CurrentGoalTaskKey: a.CurrentGoalTaskKey,
		LastGoalDeliveryAt: a.LastGoalDeliveryAt, GoalConfigRevision: a.GoalConfigRevision,
		PolicyHalted: a.ErrorReason != "", Halted: haltKind != "",
	}
}

// SetError halts an agent's loop with a reason: a non-empty error_reason keeps
// the engine from launching iterations until Start clears it. error_reason is owned solely by
// SetError/ClearError (Update never touches it, mirroring SetGroup).
func (s *Store) SetError(name, reason string) error {
	res, err := s.db.Exec(`UPDATE agents SET error_reason=? WHERE name=?`, reason, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetIdleStopped cleanly halts an agent's loop after the idle-autostop threshold
// is reached: it clears the enabled switch, and
// records a non-error reason in status_message (with its timestamp) in one
// statement. It deliberately does NOT touch error_reason, so the agent
// surfaces as derived state=stopped (a gentle stop, like Manager.Stop) rather
// than error. Mirrors SetError's single-write shape but for a clean, expected
// halt.
func (s *Store) SetIdleStopped(name, reason, updated string) error {
	res, err := s.db.Exec(`UPDATE agents SET enabled=0, status_message=?, status_updated=? WHERE name=?`,
		reason, updated, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// ClearError clears an agent's halt reason (called on the next successful start).
func (s *Store) ClearError(name string) error {
	res, err := s.db.Exec(`UPDATE agents SET error_reason='' WHERE name=?`, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// StartResetIdle establishes the idle-autostop restart boundary and clears any
// stale idle-stop status residue. Called on Start/restart alongside ClearError.
// It (1) moves idle_reset_rowid to the newest iteration rowid so IdleStreak counts
// only iterations after this Start — granting a fresh max_idle_iterations budget
// instead of re-tripping on the pre-restart streak — and (2) clears status_message
// only when it still holds the idle_limit reason SetIdleStopped wrote, so a real
// agent-authored status is never clobbered. Both happen in one statement.
func (s *Store) StartResetIdle(name string) error {
	res, err := s.db.Exec(`UPDATE agents SET
		idle_reset_rowid = COALESCE((SELECT MAX(rowid) FROM iterations WHERE agent=?), 0),
		status_message = CASE WHEN status_message LIKE ? THEN '' ELSE status_message END
		WHERE name=?`, name, IdleStopPrefix+"%", name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetStatus records the agent-authored status message ("what I'm doing now") and
// its update timestamp in one statement. status_message/status_updated are owned
// solely by SetStatus (Update never touches them, mirroring SetError/SetGroup),
// so an agent's status line survives an unrelated config Update.
func (s *Store) SetStatus(name, message, updated string) error {
	res, err := s.db.Exec(`UPDATE agents SET status_message=?, status_updated=? WHERE name=?`,
		message, updated, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetAlias sets (or clears with "") an agent's display alias. Owned solely by
// this setter — Update never touches alias, mirroring SetGroup/SetStatus.
func (s *Store) SetAlias(name, alias string) error {
	res, err := s.db.Exec(`UPDATE agents SET alias=? WHERE name=?`, alias, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetNotes sets (or clears with "") an agent's free-form notes. Owned solely by
// this setter — Update never touches notes.
func (s *Store) SetNotes(name, notes string) error {
	res, err := s.db.Exec(`UPDATE agents SET notes=? WHERE name=?`, notes, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetSchedule sets (or clears with "") an agent's loop schedule. The caller
// stores the normalized rule (schedule.NormalizeRRule). Owned solely by this
// setter — Update never touches the schedule.
func (s *Store) SetSchedule(name, rule string) error {
	res, err := s.db.Exec(`UPDATE agents SET schedule_rrule=? WHERE name=?`, rule, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// SetColor sets (or clears with "") an agent's accent color. Owned solely by
// this setter — Update never touches color, mirroring SetAlias/SetNotes.
func (s *Store) SetColor(name, color string) error {
	res, err := s.db.Exec(`UPDATE agents SET color=? WHERE name=?`, color, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// A missing identity must fail the scan. An inner join would hide that
// agent from a module deciding which local records to remove.
const selectAgentsSQL = `SELECT a.name, a.image_ref, a.image_digest, a.created_at, a.error_reason, a.cwd,
		a.harness_type, a.model, a.effort, a.interactive, a.enabled, a.interval_s, a.timeout_s,
		a.hard_timeout_s, a.on_timeout, a.on_error, a.user_prompt, a.env, a.plugins,
		a.messages_batch, a.messages_max_queue, a."group", a.status_message, a.status_updated,
		a.alias, a.notes, a.color, a.max_idle_iterations, a.goal_enabled, a.goal_wait_customer_timeout_s,
		a.goal_delivery_cooldown_s, a.ai_stall_timeout_s, a.last_goal_delivery_at, a.current_goal_task_key,
		a.goal_config_revision, a.schedule_rrule, a.mail_instant_senders, i.incarnation, i.event_after
		FROM agents AS a LEFT JOIN agent_identities AS i ON i.name = a.name`

const getAgentSQL = selectAgentsSQL + ` WHERE a.name=?`

func (s *Store) Get(name string) (Agent, error) {
	return scanAgent(s.db.QueryRow(getAgentSQL, name))
}

// ModuleAgent reads one agent through the read pool for the module projection.
func (s *Store) ModuleAgent(name string) (Agent, error) {
	return scanAgent(s.read.QueryRow(getAgentSQL, name))
}

// ModuleAgentTx reads an agent and its lifetime in the caller's transaction.
// Only a missing agent counts as absent. A missing identity fails the scan.
func ModuleAgentTx(tx *sql.Tx, name string) (modproto.AgentView, bool, error) {
	a, err := scanAgent(tx.QueryRow(getAgentSQL, name))
	if errors.Is(err, ErrNotFound) {
		return modproto.AgentView{}, false, nil
	}
	if err != nil {
		return modproto.AgentView{}, false, err
	}
	return a.ModuleView(), true, nil
}

// RuntimeSnapshot keeps agent settings and secrets from the same generation
// even if the agent is replaced between reads.
func (s *Store) RuntimeSnapshot(ctx context.Context, name string) (Agent, map[string]string, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Agent{}, nil, err
	}
	defer tx.Rollback()
	ag, err := scanAgent(tx.QueryRowContext(ctx, getAgentSQL, name))
	if err != nil {
		return Agent{}, nil, err
	}
	secrets, err := readSecrets(tx.QueryContext(ctx, secretMapSQL, name))
	if err != nil {
		return Agent{}, nil, err
	}
	return ag, secrets, tx.Commit()
}

func (s *Store) List() ([]Agent, error) {
	rows, err := s.read.Query(selectAgentsSQL + ` ORDER BY a.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Delete removes the agent row and its core rows (store.PhaseCore) in one
// transaction. A missing agent row still clears orphaned core rows and then
// reports ErrNotFound.
func (s *Store) Delete(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	deleted, err := store.DeleteAgentRows(tx, name, store.PhaseCore)
	if err != nil {
		return err
	}
	if deleted["agents"] == 0 {
		// Orphaned core rows are still cleared, but no agent was removed.
		if err := tx.Commit(); err != nil {
			return err
		}
		return ErrNotFound
	}
	if err := s.appendRemoved(tx, name, "purge"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appended()
	return nil
}

// Remove deletes the agent row and its settings in one transaction, and keeps
// its history: the store.AgentTables marked KeepOnRemove (iterations with
// their tags, ai_requests) and the letters the agent sent.
func (s *Store) Remove(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	deleted, err := store.DeleteRemovableAgentRows(tx, name)
	if err != nil {
		return err
	}
	if deleted["agents"] == 0 {
		return ErrNotFound
	}
	if err := s.appendRemoved(tx, name, "remove"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appended()
	return nil
}

// DisableKept turns the agent off and writes agent.removed with mode "keep" in
// one transaction: the keep mode of a remove. a.Enabled is forced to false.
func (s *Store) DisableKept(a Agent) error {
	a.Enabled = false
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := updateAgentTx(tx, s.now, a); err != nil {
		return err
	}
	if err := s.appendRemoved(tx, a.Name, "keep"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appended()
	return nil
}

// HasAgentRows reports whether any registry table still holds rows of the
// agent that removal can delete, with or without its agents row.
func (s *Store) HasAgentRows(name string) (bool, error) {
	n, err := store.CountAgentRows(s.db, name)
	return n > 0, err
}

// PurgeAgentData deletes every agent-keyed row Delete leaves behind, so a real
// (purge) remove leaves nothing orphaned: the store.PhaseData tables of
// store.AgentTables, keyed by the agent name (subscriptions/schedules/
// scripts/script_result_outbox/ai_requests/retention_policies,
// plus subscription deliveries) or by the scope "agent:<name>"
// (budgets). All live in
// the one SQLite DB. The deletes share one transaction so script completion
// cannot enqueue a result between clearing scripts and clearing their outbox,
// and any statement failure rolls the entire purge back. It is a no-op-safe
// superset: rows that never existed simply match nothing.
func (s *Store) PurgeAgentData(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := store.DeleteAgentRows(tx, name, store.PhaseData); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Exists(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM agents WHERE name=?`, name).Scan(&n)
	return n > 0, err
}

// SetGroup sets (or clears, with "") an agent's group membership. It is the
// only writer of the agents."group" column besides Create, so env-only Update
// calls during reconcile never clobber membership.
func (s *Store) SetGroup(name, group string) error {
	res, err := s.db.Exec(`UPDATE agents SET "group"=? WHERE name=?`, group, name)
	if err != nil {
		return err
	}
	return affected(res)
}

// ListByGroup returns the members of a group, ordered by name.
func (s *Store) ListByGroup(group string) ([]Agent, error) {
	rows, err := s.db.Query(selectAgentsSQL+` WHERE a."group"=? ORDER BY a.name`, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) NextIterationID(agentName string, now time.Time) (string, error) {
	ts := now.UTC().Format("20060102150405")
	prefix := agentName + "-" + ts + "-"
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM iterations WHERE id LIKE ?`, prefix+"%").Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%d", prefix, n+1), nil
}

// CreateIteration inserts test fixtures without a live agent.
func (s *Store) CreateIteration(it Iteration) error {
	return s.createIteration(it, nil, nil)
}

// CreateOwnedIteration inserts a row only for the agent that began the launch.
// A manual session collision starts terminal, so its iteration.finished event
// commits with the insert.
func (s *Store) CreateOwnedIteration(it Iteration, incarnation string) error {
	if incarnation == "" {
		return store.ErrAgentChanged
	}
	return s.createIteration(it, &incarnation, nil)
}

// IterationRecorded confirms a committed automatic start even after cleanup.
func (s *Store) IterationRecorded(effect store.ModuleEffect) (bool, error) {
	return effect.Recorded(s.read)
}

// CreateAutomaticIteration rechecks launch eligibility under the single writer.
// A rejected insert rolls back both the receipt and iteration.
func (s *Store) CreateAutomaticIteration(it Iteration, effect store.ModuleEffect, valid func(Agent) bool) error {
	return s.createIteration(it, &effect.Incarnation, func(tx *sql.Tx) error {
		a, err := scanAgent(tx.QueryRow(getAgentSQL, it.Agent))
		if err != nil {
			return err
		}
		if !valid(a) {
			return store.ErrAgentChanged
		}
		seen, err := effect.Record(tx)
		if err != nil {
			return err
		}
		if seen {
			return store.ErrEffectConflict
		}
		return nil
	})
}

func (s *Store) createIteration(it Iteration, incarnation *string, guard func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if incarnation != nil {
		var owned bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM agent_identities
			WHERE name = ? AND incarnation = ?)`, it.Agent, *incarnation).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return store.ErrAgentChanged
		}
	}
	if guard != nil {
		if err := guard(tx); err != nil {
			return err
		}
	}
	// productive is intentionally omitted: it relies on the column DEFAULT 1, so a
	// fresh iteration (and one that ends no_i_am_done) stays productive until an
	// explicit `i-am-done --idle` flips it via SetIterationDone.
	_, err = tx.Exec(`INSERT INTO iterations
		(id, agent, trigger, status, started_at, ended_at, exit_code, done_flag, prompt_path, cpu_ms, mem_peak_kb,
		 image_ref, image_version, image_digest, prompt_template_sha256)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		it.ID, it.Agent, it.Trigger, it.Status, it.StartedAt, it.EndedAt,
		it.ExitCode, b2i(it.DoneFlag), it.PromptPath, it.CPUMs, it.MemPeakKB,
		it.ImageRef, it.ImageVersion, it.ImageDigest, it.PromptTemplateSHA256)
	if err != nil {
		return err
	}
	terminal := it.Status != IterationRunning
	if terminal {
		if err := s.appendFinished(tx, it, IterationEnd{}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if terminal {
		s.appended()
	}
	return nil
}

// IterationEnd is what the loop knows of an iteration it finalizes and the
// row does not hold: the focus its prompt was prepared with and when.
type IterationEnd struct {
	// FocusKey is "" when the iteration had no focus or the loop lost it in
	// a daemon restart.
	FocusKey string
	// PreparedAt is the moment sent as At to iteration.prepare; zero when
	// the iteration was not prepared.
	PreparedAt time.Time
}

// appendFinished writes iteration.finished for the terminal row it in tx.
func (s *Store) appendFinished(tx *sql.Tx, it Iteration, end IterationEnd) error {
	data := map[string]any{"iteration": it.ID, "focus_key": end.FocusKey,
		"finished_at": it.EndedAt, "status": string(it.Status)}
	if !end.PreparedAt.IsZero() {
		data["prepared_at"] = end.PreparedAt.UTC().Format(time.RFC3339Nano)
	}
	return modevents.AppendTx(tx, modproto.EventIterationFinished, it.Agent, data, s.now())
}

// AppendChanged writes agent.changed for the agent with the reason, in a
// transaction of its own, and notifies the event log.
func (s *Store) AppendChanged(name, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := modevents.AppendTx(tx, modproto.EventAgentChanged, name, map[string]any{"reason": reason}, s.now()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appended()
	return nil
}

// RecordAIRequest updates only the matching live iteration. Requests arriving
// after completion or with stale attribution are intentionally ignored.
func (s *Store) RecordAIRequest(agentName, iterationID string, at time.Time) error {
	ts := store.FormatTime(at)
	_, err := s.db.Exec(`UPDATE iterations SET last_ai_request_at=?
		WHERE agent=? AND id=? AND status='running'
		AND (last_ai_request_at='' OR last_ai_request_at < ?)`,
		ts, agentName, iterationID, ts)
	return err
}

// InitializeIterationTimeout persists the timeout snapshot from the one clock
// sample made immediately before shim spawn. A zero soft period has no soft
// deadline; a non-positive hard period has no explicit hard deadline.
func (s *Store) InitializeIterationTimeout(id string, periodS, hardPeriodS int, now time.Time) error {
	var softDeadline, hardDeadline any
	if periodS > 0 {
		softDeadline = store.FormatTime(now.Add(time.Duration(periodS) * time.Second))
	}
	if hardPeriodS > 0 {
		hardDeadline = store.FormatTime(now.Add(time.Duration(hardPeriodS) * time.Second))
	}
	res, err := s.db.Exec(`UPDATE iterations SET timeout_period_s=?, timeout_deadline=?,
		hard_timeout_deadline=?, timeout_extensions=0, timeout_triggered_at=NULL WHERE id=?`,
		periodS, softDeadline, hardDeadline, id)
	if err != nil {
		return err
	}
	return affected(res)
}

// ExtendIterationTimeout atomically validates and advances the persisted
// timeout snapshot. Keeping the read, expiry check, and write in one SQLite
// transaction makes concurrent extensions additive and lets a terminal update
// win if it commits first.
func (s *Store) ExtendIterationTimeout(agentName, id string, now time.Time) (Iteration, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Iteration{}, err
	}
	defer tx.Rollback()
	row := tx.QueryRow(`SELECT id, agent, trigger, status, started_at, ended_at,
		exit_code, done_flag, productive, prompt_path, cpu_ms, mem_peak_kb,
			timeout_period_s, timeout_deadline, hard_timeout_deadline,
			timeout_extensions, timeout_triggered_at, image_ref, image_version, image_digest, prompt_template_sha256, last_ai_request_at
		FROM iterations WHERE agent=? AND id=?`, agentName, id)
	it, err := scanIteration(row)
	if err != nil {
		return Iteration{}, err
	}
	if it.Status != IterationRunning || it.TimeoutTriggeredAt != nil {
		return Iteration{}, ErrTimeoutNotExtendable
	}
	if it.TimeoutPeriodS == nil {
		return Iteration{}, ErrTimeoutNotExtendable
	}
	if *it.TimeoutPeriodS <= 0 {
		return Iteration{}, ErrNoIterationTimeout
	}
	if it.TimeoutDeadline == nil || it.HardTimeoutDeadline == nil {
		return Iteration{}, ErrTimeoutNotExtendable
	}
	soft, err := store.ParseTime(*it.TimeoutDeadline)
	if err != nil {
		return Iteration{}, fmt.Errorf("parse timeout deadline: %w", err)
	}
	hard, err := store.ParseTime(*it.HardTimeoutDeadline)
	if err != nil {
		return Iteration{}, fmt.Errorf("parse hard timeout deadline: %w", err)
	}
	if !now.Before(soft) || !now.Before(hard) {
		return Iteration{}, ErrTimeoutNotExtendable
	}
	period := time.Duration(*it.TimeoutPeriodS) * time.Second
	newSoft := store.FormatTime(soft.Add(period))
	newHard := store.FormatTime(hard.Add(period))
	res, err := tx.Exec(`UPDATE iterations SET timeout_deadline=?, hard_timeout_deadline=?,
		timeout_extensions=timeout_extensions+1
		WHERE id=? AND agent=? AND status='running' AND timeout_triggered_at IS NULL`,
		newSoft, newHard, id, agentName)
	if err != nil {
		return Iteration{}, err
	}
	if err := affected(res); err != nil {
		return Iteration{}, ErrTimeoutNotExtendable
	}
	if err := tx.Commit(); err != nil {
		return Iteration{}, err
	}
	it.TimeoutDeadline = &newSoft
	it.HardTimeoutDeadline = &newHard
	it.TimeoutExtensions++
	return it, nil
}

// MarkIterationTimeoutTriggered records the durable start of soft-timeout
// enforcement. The expected deadline makes the update a CAS: an extension
// that commits after the observer's read wins and the stale observer must not
// kill the iteration. It also only succeeds for a still-running iteration.
func (s *Store) MarkIterationTimeoutTriggered(agentName, id, expectedDeadline, at string) (bool, error) {
	res, err := s.db.Exec(`UPDATE iterations SET timeout_triggered_at=?
		WHERE id=? AND agent=? AND status='running' AND timeout_triggered_at IS NULL
		AND timeout_deadline=?`, at, id, agentName, expectedDeadline)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UpdateIteration updates the mutable result fields of an iteration. It does
// not touch done_flag, which is owned exclusively by SetIterationDone, nor
// prompt_path, which is owned exclusively by SetIterationPromptPath. Passing
// an Iteration with those fields unset must never clobber values written by
// those setters.
//
// Tests only: no production code calls it. It writes no event, so a terminal
// status written here reaches no reader of iteration.finished; production
// ends an iteration through FinalizeRunningIteration, or creates it terminal
// with CreateOwnedIteration. Both write the event in the same transaction.
func (s *Store) UpdateIteration(it Iteration) error {
	res, err := s.db.Exec(`UPDATE iterations SET status=?, ended_at=?, exit_code=?,
		cpu_ms=?, mem_peak_kb=? WHERE id=?`,
		it.Status, it.EndedAt, it.ExitCode, it.CPUMs, it.MemPeakKB, it.ID)
	if err != nil {
		return err
	}
	return affected(res)
}

// FinalizeRunningIteration atomically changes one running iteration to the
// supplied terminal result. It reports false without changing the row when
// the agent was replaced or removed, or another writer already won.
// The terminal write and its iteration.finished event, which carries end,
// commit in one transaction.
func (s *Store) FinalizeRunningIteration(it Iteration, end IterationEnd, incarnation string) (bool, error) {
	if incarnation == "" {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE iterations SET status=?, ended_at=?, exit_code=?,
		cpu_ms=?, mem_peak_kb=? WHERE id=? AND agent=? AND status='running'
		AND EXISTS (SELECT 1 FROM agent_identities i WHERE i.name = iterations.agent AND i.incarnation = ?)`,
		it.Status, it.EndedAt, it.ExitCode, it.CPUMs, it.MemPeakKB, it.ID, it.Agent, incarnation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if err := s.appendFinished(tx, it, end); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.appended()
	return true, nil
}

// SetIterationDone flips done_flag and records whether the iteration was
// productive. productive=false is written only when the agent self-declared the
// pass idle (`i-am-done --idle`); a plain done passes productive=true.
func (s *Store) SetIterationDone(id string, productive bool) error {
	res, err := s.db.Exec(`UPDATE iterations SET done_flag=1, productive=? WHERE id=?`, b2i(productive), id)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) SetIterationPromptPath(id, path string) error {
	res, err := s.db.Exec(`UPDATE iterations SET prompt_path=? WHERE id=?`, path, id)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) GetIteration(agentName, id string) (Iteration, error) {
	row := s.db.QueryRow(`SELECT id, agent, trigger, status, started_at, ended_at,
		exit_code, done_flag, productive, prompt_path, cpu_ms, mem_peak_kb,
		timeout_period_s, timeout_deadline, hard_timeout_deadline,
		timeout_extensions, timeout_triggered_at, image_ref, image_version, image_digest, prompt_template_sha256, last_ai_request_at
		FROM iterations WHERE agent=? AND id=?`, agentName, id)
	return scanIteration(row)
}

func (s *Store) ListIterations(agentName string) ([]Iteration, error) {
	return s.FindIterations(agentName, IterationFilter{})
}

// RecentModuleIterations returns at most 64 iterations of any status in
// insertion order, newest first, through the read pool.
func (s *Store) RecentModuleIterations(agentName string) ([]modproto.IterationView, error) {
	rows, err := s.read.Query(`SELECT id, status, ended_at FROM iterations
		WHERE agent=? ORDER BY rowid DESC LIMIT 64`, agentName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanModuleIterations(rows)
}

// TerminalModuleIterations returns at most 64 ended iterations by their end
// time and then id, newest first, through the read pool.
func (s *Store) TerminalModuleIterations(agentName string) ([]modproto.IterationView, error) {
	rows, err := s.read.Query(`SELECT id, status, ended_at FROM iterations
		WHERE agent=? AND ended_at <> '' ORDER BY ended_at DESC, id DESC LIMIT 64`, agentName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanModuleIterations(rows)
}

func scanModuleIterations(rows *sql.Rows) ([]modproto.IterationView, error) {
	out := make([]modproto.IterationView, 0)
	for rows.Next() {
		var view modproto.IterationView
		if err := rows.Scan(&view.ID, &view.Status, &view.EndedAt); err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, rows.Err()
}

// IterationTimes are the start times of an agent's running iteration and of
// its most recent iteration in any status, in the stored format. Running is
// empty while no iteration runs.
type IterationTimes struct {
	Running string
	Last    string
}

// IterationTimesByAgent reads the IterationTimes of every agent that has an
// iteration in one query; an agent without one is absent from the map. An
// agent runs one iteration at a time, so a running iteration is its newest
// one: each agent costs one lookup in idx_iterations_agent instead of a scan
// of its whole history, which matters because agent.ps is polled.
func (s *Store) IterationTimesByAgent() (map[string]IterationTimes, error) {
	rows, err := s.db.Query(`SELECT a.name,
		CASE WHEN i.status = 'running' THEN i.started_at ELSE '' END,
		i.started_at
		FROM agents a JOIN iterations i ON i.rowid = (
			SELECT rowid FROM iterations WHERE agent = a.name ORDER BY started_at DESC LIMIT 1)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]IterationTimes{}
	for rows.Next() {
		var name string
		var times IterationTimes
		if err := rows.Scan(&name, &times.Running, &times.Last); err != nil {
			return nil, err
		}
		out[name] = times
	}
	return out, rows.Err()
}

// IdleStreak returns how many of the most-recent iterations the agent
// self-declared idle (productive=0), counted newest-first and stopping at the
// first productive iteration. Abnormal outcomes (timeout/harness_error/
// no_i_am_done) default to productive=1 (Task 1), so they break the streak
// rather than extend it. The count is bounded to iterations after the last
// Start/restart (agents.idle_reset_rowid, written by StartResetIdle): a restart
// grants a fresh idle budget rather than re-tripping on the historical streak.
// Derived purely from persisted rows, so it is restart-safe: a daemon restart
// mid-streak recomputes the same count (the boundary is persisted too).
func (s *Store) IdleStreak(agentName string) (int, error) {
	// rowid DESC is true insertion order (newest-first), robust against
	// same-second started_at ties and the lexical ordering of numeric id
	// suffixes; iterations is a rowid table, so rowid is monotonic and stable.
	// The rowid > boundary predicate scopes the streak to iterations recorded
	// since this agent's last Start (see StartResetIdle).
	rows, err := s.db.Query(`SELECT i.productive FROM iterations i
		WHERE i.agent=?
		  AND i.rowid > (SELECT idle_reset_rowid FROM agents WHERE name=?)
		ORDER BY i.rowid DESC`, agentName, agentName)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	streak := 0
	for rows.Next() {
		var productive int
		if err := rows.Scan(&productive); err != nil {
			return 0, err
		}
		if productive != 0 {
			break
		}
		streak++
	}
	return streak, rows.Err()
}

func (s *Store) SecretSet(agentName, key, value string) error {
	_, err := s.db.Exec(`INSERT INTO secrets(agent, key, value) VALUES (?,?,?)
		ON CONFLICT(agent, key) DO UPDATE SET value=excluded.value`, agentName, key, value)
	return err
}

func (s *Store) SecretKeys(agentName string) ([]string, error) {
	rows, err := s.db.Query(`SELECT key FROM secrets WHERE agent=? ORDER BY key`, agentName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

const secretMapSQL = `SELECT key, value FROM secrets WHERE agent=?`

func (s *Store) SecretMap(agentName string) (map[string]string, error) {
	return readSecrets(s.db.Query(secretMapSQL, agentName))
}

func readSecrets(rows *sql.Rows, err error) (map[string]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) SecretRemove(agentName, key string) error {
	res, err := s.db.Exec(`DELETE FROM secrets WHERE agent=? AND key=?`, agentName, key)
	if err != nil {
		return err
	}
	return affected(res)
}

type scanner interface{ Scan(dest ...any) error }

func scanAgent(row scanner) (Agent, error) {
	var a Agent
	var interactive, enabled, goalEnabled int
	var env, plugins string
	var instantSenders sql.NullString
	err := row.Scan(&a.Name, &a.ImageRef, &a.ImageDigest, &a.CreatedAt, &a.ErrorReason, &a.Cwd,
		&a.HarnessType, &a.Model, &a.Effort, &interactive, &enabled, &a.IntervalS,
		&a.TimeoutS, &a.HardTimeoutS, &a.OnTimeout, &a.OnError, &a.UserPrompt, &env, &plugins,
		&a.MessagesBatch, &a.MessagesMaxQueue, &a.Group, &a.StatusMessage, &a.StatusUpdated, &a.Alias, &a.Notes, &a.Color,
		&a.MaxIdleIterations, &goalEnabled, &a.GoalWaitCustomerTimeoutS, &a.GoalDeliveryCooldownS, &a.AIStallTimeoutS, &a.LastGoalDeliveryAt, &a.CurrentGoalTaskKey,
		&a.GoalConfigRevision, &a.ScheduleRRule, &instantSenders, &a.incarnation, &a.eventAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, err
	}
	if !modproto.ValidAgentIncarnation(a.incarnation) || a.eventAfter < 0 {
		return Agent{}, fmt.Errorf("invalid identity for agent %s", a.Name)
	}
	a.Interactive = interactive != 0
	a.Enabled = enabled != 0
	a.GoalEnabled = goalEnabled != 0
	if err := json.Unmarshal([]byte(env), &a.Env); err != nil {
		return Agent{}, fmt.Errorf("decode env of %s: %w", a.Name, err)
	}
	if err := json.Unmarshal([]byte(plugins), &a.Plugins); err != nil {
		return Agent{}, fmt.Errorf("decode plugins of %s: %w", a.Name, err)
	}
	if instantSenders.Valid {
		a.MailInstantSenders = []string{}
		if err := json.Unmarshal([]byte(instantSenders.String), &a.MailInstantSenders); err != nil {
			return Agent{}, fmt.Errorf("decode mail_instant_senders of %s: %w", a.Name, err)
		}
	}
	return a, nil
}

func scanIteration(row scanner) (Iteration, error) {
	var it Iteration
	var done, productive int
	err := row.Scan(&it.ID, &it.Agent, &it.Trigger, &it.Status, &it.StartedAt, &it.EndedAt,
		&it.ExitCode, &done, &productive, &it.PromptPath, &it.CPUMs, &it.MemPeakKB,
		&it.TimeoutPeriodS, &it.TimeoutDeadline, &it.HardTimeoutDeadline,
		&it.TimeoutExtensions, &it.TimeoutTriggeredAt, &it.ImageRef, &it.ImageVersion, &it.ImageDigest, &it.PromptTemplateSHA256, &it.LastAIRequestAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Iteration{}, ErrNotFound
	}
	if err != nil {
		return Iteration{}, err
	}
	it.DoneFlag = done != 0
	it.Productive = productive != 0
	return it, nil
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
