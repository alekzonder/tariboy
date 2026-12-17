package mail

import (
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
)

// DataKeyPattern is the form of a Match.Data key: a plain JSON object key
// that is safe in a JSON path.
const DataKeyPattern = `^[a-z][a-z0-9_]*$`

var dataKeyPattern = regexp.MustCompile(DataKeyPattern)

// ValidDataKey reports whether key may be a Match.Data key.
func ValidDataKey(key string) bool { return dataKeyPattern.MatchString(key) }

// defaultMatchLimit is the page size of ListMatching when Limit is not set.
const defaultMatchLimit = 100

// Match selects letters for CloseMatching and ListMatching. Kinds is
// required: the statement always carries kind IN (Kinds), so a selection
// never leaves the kinds a caller owns. Every other set field narrows the
// selection.
type Match struct {
	// IDs are letter ids; Kinds the letter kinds; Author the principals the
	// letters speak for: data.from when it is a non-empty string, else the
	// sender. An empty Author means no author filter, unlike
	// CloseTaskQuestionsTx with no askers, which closes nothing: a caller that
	// means "letters of these authors" and has no authors must not make the
	// call. An empty string in Author is refused.
	IDs, Kinds, Author []string
	// To is the recipient.
	To string
	// Data are top-level data keys and the string value each must hold. A
	// letter whose data is not valid JSON matches no key.
	Data map[string]string
	// CreatedBefore keeps the letters created at or before it; zero: no bound.
	CreatedBefore time.Time
	// OpenOnly keeps the open letters. CloseMatching always sets it.
	OpenOnly bool
	// IdempotencyKey is the stored idempotency key, as written.
	IdempotencyKey string
	// Newest orders newest first; the default is oldest first.
	Newest bool
	// Limit bounds ListMatching; zero or less means defaultMatchLimit.
	Limit int
}

// where returns the condition of the match and its arguments. Values are
// bound; a data key is validated and goes into a bound JSON path as well.
func (match Match) where() (string, []any, error) {
	if len(match.Kinds) == 0 {
		return "", nil, errInvalid("kinds are required")
	}
	conds := []string{`kind IN (` + inPlaceholders(len(match.Kinds)) + `)`}
	args := make([]any, 0, len(match.Kinds))
	for _, k := range match.Kinds {
		args = append(args, k)
	}
	if len(match.IDs) > 0 {
		conds = append(conds, `id IN (`+inPlaceholders(len(match.IDs))+`)`)
		for _, id := range match.IDs {
			args = append(args, id)
		}
	}
	if match.To != "" {
		conds, args = append(conds, `recipient = ?`), append(args, match.To)
	}
	keys := make([]string, 0, len(match.Data))
	for k := range match.Data {
		if !dataKeyPattern.MatchString(k) {
			return "", nil, errInvalid("data key %q must match %s", k, dataKeyPattern)
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		conds = append(conds, `CASE WHEN json_valid(data) THEN json_extract(data, ?) END = ?`)
		args = append(args, "$."+k, match.Data[k])
	}
	if len(match.Author) > 0 {
		conds = append(conds, `COALESCE(NULLIF(CASE WHEN json_valid(data) THEN json_extract(data, '$.from') END, ''), sender)
			IN (`+inPlaceholders(len(match.Author))+`)`)
		for _, a := range match.Author {
			if a == "" {
				return "", nil, errInvalid("an author must not be empty")
			}
			args = append(args, a)
		}
	}
	if !match.CreatedBefore.IsZero() {
		conds, args = append(conds, `created_at <= ?`), append(args, store.FormatTime(match.CreatedBefore))
	}
	if match.IdempotencyKey != "" {
		conds, args = append(conds, `idempotency_key = ?`), append(args, match.IdempotencyKey)
	}
	if match.OpenOnly {
		conds = append(conds, openSQL)
	}
	return strings.Join(conds, ` AND `), args, nil
}

// CloseMatching closes the open letters match selects with note as their
// close note, in one statement, and returns how many it closed. It sets
// answered_at and close_note and nothing else, so a repeated call closes
// nothing more.
func (m *Mail) CloseMatching(match Match, note string) (int, error) {
	return m.CloseMatchingGuarded(match, note, nil)
}

// CloseMatchingGuarded checks guard on the writer before updating even if no
// letters match. False means an obsolete close, with no change. A nil guard
// keeps CloseMatching's single statement without an explicit transaction.
func (m *Mail) CloseMatchingGuarded(match Match, note string, guard func(*sql.Tx) (bool, error)) (int, error) {
	if note == "" {
		return 0, errInvalid("note is required")
	}
	match.OpenOnly = true
	where, args, err := match.where()
	if err != nil {
		return 0, err
	}
	exec := m.db.Exec
	var tx *sql.Tx
	if guard != nil {
		tx, err = m.db.Begin()
		if err != nil {
			return 0, err
		}
		defer tx.Rollback()
		if ok, err := guard(tx); err != nil || !ok {
			return 0, err
		}
		exec = tx.Exec
	}
	res, err := exec(`UPDATE mail SET answered_at = ?, close_note = ? WHERE `+where,
		append([]any{formatNow(m.now()), note}, args...)...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	return int(n), nil
}

// ListMatching returns the letters match selects, oldest first unless
// match.Newest, at most match.Limit of them.
func (m *Mail) ListMatching(match Match) ([]Letter, error) {
	where, args, err := match.where()
	if err != nil {
		return nil, err
	}
	order := `created_at, seq`
	if match.Newest {
		order = `created_at DESC, seq DESC`
	}
	limit := match.Limit
	if limit <= 0 {
		limit = defaultMatchLimit
	}
	rows, err := m.db.Query(`SELECT `+letterColumns+` FROM mail WHERE `+where+` ORDER BY `+order+` LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	return scanLetters(rows)
}
