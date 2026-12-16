// Package ailimits keeps the AI spending limits modules register in the
// core. A limit caps the summed cost of the AI requests whose label (task_id
// or epic_id) is one of its values; the AI proxy asks Check on every request
// and refuses one under an exhausted limit. A module replaces its whole set
// at once. The core knows nothing of what a value means: the tasks module
// makes one limit per task with a budget, whose values are the keys of the
// task's subtree.
package ailimits

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Bounds of one limit.
const (
	// MaxValues bounds the values of one limit. A module replaces its whole
	// set in one call, so one oversized limit refuses every limit: the bound
	// stays far above a real subtree. The module API bounds the value sets
	// of ai/usage/sum by the same two values.
	MaxValues = 100000
	// MaxValueBytes bounds the length of one value.
	MaxValueBytes = 128
	maxMessageLen = 200
	maxScopeLen   = 100
)

// The two labels a limit may be over: the lease labels the AI proxy records
// in the ai_requests columns of the same names.
const (
	labelTaskID = "task_id"
	labelEpicID = "epic_id"
)

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{0,63}$`)

// ErrInvalid is wrapped by every error that refuses a limit the caller sent:
// a field out of its bounds or two limits of one id. The module API answers
// it with 400 invalid_argument.
var ErrInvalid = errors.New("invalid AI limit")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Store reads and writes the limits. Writes go through the single writer
// connection; Check and Sum read through the read-only pool, so the request
// path never waits for or opens a write.
type Store struct {
	db   *sql.DB
	read *sql.DB
}

// New builds the limit store over the daemon's store.
func New(st *store.Store) *Store {
	return &Store{db: st.DB, read: st.Reader()}
}

// Hit is the exhausted limit that refuses a request and what its values spent.
type Hit struct {
	Module, ID, Message, Scope string
	LimitUSD, SpentUSD         float64
}

// column maps a label to its ai_requests column. The label is never put into
// SQL itself: only these two fixed names are.
func column(label string) (string, error) {
	switch label {
	case labelTaskID:
		return "task_id", nil
	case labelEpicID:
		return "epic_id", nil
	}
	return "", invalid("label %q is neither %s nor %s", label, labelTaskID, labelEpicID)
}

// Validate checks one limit against its bounds. The error wraps ErrInvalid
// and names the field.
func Validate(l modproto.AILimit) error {
	if !idRE.MatchString(l.ID) {
		return invalid("id %q does not match %s", l.ID, idRE)
	}
	if _, err := column(l.Label); err != nil {
		return fmt.Errorf("limit %s: %w", l.ID, err)
	}
	if n := len(l.Values); n < 1 || n > MaxValues {
		return invalid("limit %s: values: %d values; want 1 to %d", l.ID, n, MaxValues)
	}
	for i, v := range l.Values {
		if len(v) < 1 || len(v) > MaxValueBytes {
			return invalid("limit %s: values[%d]: %d bytes; want 1 to %d", l.ID, i, len(v), MaxValueBytes)
		}
	}
	if math.IsNaN(l.LimitUSD) || math.IsInf(l.LimitUSD, 0) || l.LimitUSD <= 0 {
		return invalid("limit %s: limit_usd %v is not a finite amount above 0", l.ID, l.LimitUSD)
	}
	if err := oneLine(l.Message, maxMessageLen); err != nil {
		return invalid("limit %s: message: %v", l.ID, err)
	}
	if err := oneLine(l.Scope, maxScopeLen); err != nil {
		return invalid("limit %s: scope: %v", l.ID, err)
	}
	return nil
}

func oneLine(s string, max int) error {
	if len(s) < 1 || len(s) > max {
		return fmt.Errorf("%d bytes; want 1 to %d", len(s), max)
	}
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("not one line")
	}
	return nil
}

// stored is one limit as Replace writes it: its values sorted without
// duplicates and their digest.
type stored struct {
	modproto.AILimit
	digest string
}

func prepare(limits []modproto.AILimit) ([]stored, error) {
	out := make([]stored, 0, len(limits))
	seen := make(map[string]bool, len(limits))
	for _, l := range limits {
		if err := Validate(l); err != nil {
			return nil, err
		}
		if seen[l.ID] {
			return nil, invalid("id %s is given twice", l.ID)
		}
		seen[l.ID] = true
		l.Values = slices.Compact(slices.Sorted(slices.Values(l.Values)))
		out = append(out, stored{AILimit: l, digest: digest(l.Values)})
	}
	return out, nil
}

// digest hashes sorted values. Each value is prefixed with its length, so no
// two different sets hash the same input.
func digest(values []string) string {
	h := sha256.New()
	for _, v := range values {
		fmt.Fprintf(h, "%d:%s", len(v), v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// row is the stored head of a limit, without its values.
type row struct {
	label, message, scope, digest string
	limitUSD                      float64
}

// Replace makes limits the whole set of module in one transaction; an
// unchanged limit is not rewritten. It reports how many limits changed:
// added, altered or deleted. Every limit is validated first; when one is
// invalid nothing is stored.
func (s *Store) Replace(module string, limits []modproto.AILimit) (changed int, err error) {
	return s.ReplaceGuarded(module, limits, nil)
}

// ReplaceGuarded rechecks the caller after acquiring the sole writer.
func (s *Store) ReplaceGuarded(module string, limits []modproto.AILimit, admit func() error) (changed int, err error) {
	if module == "" {
		return 0, errors.New("ai limits: empty module name")
	}
	next, err := prepare(limits)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if admit != nil {
		if err := admit(); err != nil {
			return 0, err
		}
	}
	current, err := currentLimits(tx, module)
	if err != nil {
		return 0, err
	}
	for _, l := range next {
		old, ok := current[l.ID]
		delete(current, l.ID)
		if ok && old == (row{l.Label, l.Message, l.Scope, l.digest, l.LimitUSD}) {
			continue
		}
		if err := writeLimit(tx, module, l, ok && old.digest == l.digest); err != nil {
			return 0, err
		}
		changed++
	}
	for id := range current {
		if err := deleteLimit(tx, module, id); err != nil {
			return 0, err
		}
		changed++
	}
	return changed, tx.Commit()
}

func currentLimits(tx *sql.Tx, module string) (map[string]row, error) {
	rows, err := tx.Query(`SELECT id, label, message, scope, digest, limit_usd FROM ai_limits WHERE module = ?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]row{}
	for rows.Next() {
		var id string
		var r row
		if err := rows.Scan(&id, &r.label, &r.message, &r.scope, &r.digest, &r.limitUSD); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// writeLimit stores the head of l and, unless sameValues, its values.
func writeLimit(tx *sql.Tx, module string, l stored, sameValues bool) error {
	if _, err := tx.Exec(`INSERT INTO ai_limits(module, id, label, limit_usd, message, scope, n_values, digest)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module, id) DO UPDATE SET label = excluded.label, limit_usd = excluded.limit_usd,
			message = excluded.message, scope = excluded.scope, n_values = excluded.n_values, digest = excluded.digest`,
		module, l.ID, l.Label, l.LimitUSD, l.Message, l.Scope, len(l.Values), l.digest); err != nil {
		return err
	}
	if sameValues {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM ai_limit_values WHERE module = ? AND limit_id = ?`, module, l.ID); err != nil {
		return err
	}
	ins, err := tx.Prepare(`INSERT INTO ai_limit_values(module, limit_id, value) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for _, v := range l.Values {
		if _, err := ins.Exec(module, l.ID, v); err != nil {
			return err
		}
	}
	return nil
}

func deleteLimit(tx *sql.Tx, module, id string) error {
	if _, err := tx.Exec(`DELETE FROM ai_limit_values WHERE module = ? AND limit_id = ?`, module, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM ai_limits WHERE module = ? AND id = ?`, module, id)
	return err
}

// candidatesQuery lists the limits of a label whose values hold a value,
// narrowest first. Limits of one subtree are nested sets, so the narrowest
// is the nearest; a tie is broken by module and id.
const candidatesQuery = `SELECT l.module, l.id, l.limit_usd, l.message, l.scope
	FROM ai_limit_values v JOIN ai_limits l ON l.module = v.module AND l.id = v.limit_id
	WHERE v.value = ? AND l.label = ?
	ORDER BY l.n_values, l.module, l.id`

// limitSumQuery sums the requests whose column is a value of one limit.
// column is one of the fixed names column returns.
func limitSumQuery(column string) string {
	return `SELECT COALESCE(SUM(r.cost_usd), 0) FROM ai_requests r WHERE r.` + column +
		` IN (SELECT value FROM ai_limit_values WHERE module = ? AND limit_id = ?)`
}

// valuesSumQuery sums the requests whose column is one of a JSON array of
// values. column is one of the fixed names column returns.
func valuesSumQuery(column string) string {
	return `SELECT COALESCE(SUM(r.cost_usd), 0) FROM ai_requests r WHERE r.` + column +
		` IN (SELECT value FROM json_each(?))`
}

// round6 rounds a USD sum to micro-dollars, as the task budget did, so a sum
// of float costs compares to a limit without float noise.
func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// Check returns the exhausted limit with the fewest values among the limits
// whose label is label and whose values contain value. A limit is exhausted
// when what its values spent, rounded to micro-dollars, reaches its limit.
// It reads through the read-only pool; the candidates are read and closed
// before any sum runs. No cache: the sums run on every call.
func (s *Store) Check(label, value string) (Hit, bool, error) {
	col, err := column(label)
	if err != nil {
		return Hit{}, false, err
	}
	if value == "" {
		return Hit{}, false, nil
	}
	candidates, err := s.candidates(label, value)
	if err != nil {
		return Hit{}, false, err
	}
	for _, h := range candidates {
		var spent float64
		if err := s.read.QueryRow(limitSumQuery(col), h.Module, h.ID).Scan(&spent); err != nil {
			return Hit{}, false, err
		}
		h.SpentUSD = round6(spent)
		if h.SpentUSD >= h.LimitUSD {
			return h, true, nil
		}
	}
	return Hit{}, false, nil
}

func (s *Store) candidates(label, value string) ([]Hit, error) {
	rows, err := s.read.Query(candidatesQuery, value, label)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Module, &h.ID, &h.LimitUSD, &h.Message, &h.Scope); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Sum returns round6(SUM(cost_usd)) of the requests whose label is in values.
func (s *Store) Sum(label string, values []string) (float64, error) {
	col, err := column(label)
	if err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return 0, nil
	}
	list, err := json.Marshal(values)
	if err != nil {
		return 0, err
	}
	var spent float64
	if err := s.read.QueryRow(valuesSumQuery(col), string(list)).Scan(&spent); err != nil {
		return 0, err
	}
	return round6(spent), nil
}

// RemoveModule drops every limit of module and its values.
func (s *Store) RemoveModule(module string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM ai_limit_values WHERE module = ?`, module); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ai_limits WHERE module = ?`, module); err != nil {
		return err
	}
	return tx.Commit()
}

// Owners lists, sorted, the modules that hold a limit or a limit value.
func (s *Store) Owners() ([]string, error) {
	rows, err := s.db.Query(`SELECT module FROM ai_limits UNION SELECT module FROM ai_limit_values ORDER BY module`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var module string
		if err := rows.Scan(&module); err != nil {
			return nil, err
		}
		out = append(out, module)
	}
	return out, rows.Err()
}
