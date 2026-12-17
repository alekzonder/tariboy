// Package aiproxy is the in-daemon AI reverse proxy (spec §9): per-iteration
// attribution tokens, exact usage accounting, cost from a pricing table, a
// hot-path JSONL transcript with a background DB ingester, routing and budgets.
// store.go owns the ai_requests metadata table plus pricing/budget rows.
package aiproxy

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/groupproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// roundCost rounds a USD cost sum to 6 decimal places to avoid float64
// summation drift (e.g. 0.10+0.20 landing on 0.30000000000000004 instead of
// the nearest representable 0.3) leaking into usage/budget comparisons.
func roundCost(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// nullStr maps an empty string to a SQL NULL so untagged task/epic columns
// store NULL rather than "" (spec: NULL when untagged).
func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// AIRequest is one proxied request's metadata (spec §9). Bodies are NOT stored
// here; they live in iterations/<id>/proxy-transcript.jsonl.
type AIRequest struct {
	ID               string
	TS               string // store.TimeLayout; InsertBatch normalizes other RFC 3339 forms
	Agent            string
	Iteration        string
	ImageName        string
	ImageTag         string
	ImageDigest      string
	Provider         string // anthropic | openai
	Model            string
	InputTokens      int
	OutputTokens     int
	CacheWriteTokens int
	CacheReadTokens  int
	CostUSD          float64
	LatencyMs        int
	Status           string // ok | budget_block | auth_error | upstream_error | rate_limited | quota_probe | client_closed
	UpstreamStatus   int
	TaskID           string // native task key; "" when untagged
	EpicID           string // native top-level root key; "" when untagged
	GroupID          string // request-time group identifier; "" when ungrouped
	GroupName        string // request-time group display name; "" when ungrouped
}

type Store struct {
	GroupServices        groupproto.Services
	db                   *sql.DB
	read                 *sql.DB // read-only pool for polled reads
	clock                func() time.Time
	reportProjectionHook func()
}

func NewStore(s *store.Store, clock func() time.Time) *Store {
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: s.DB, read: s.Reader(), clock: clock}
}

// setReportProjectionHook is a private test seam for forcing a concurrent WAL
// write after the report's first projection has established its read snapshot.
func (s *Store) setReportProjectionHook(hook func()) {
	s.reportProjectionHook = hook
}

// NewRequestID returns a random hex id for an ai_requests row. rand==nil uses
// crypto/rand (the production path); tests pass a deterministic reader.
func NewRequestID(r io.Reader) string {
	if r == nil {
		r = rand.Reader
	}
	var b [12]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		// Fall back to the clock-free unique-enough hex of a fresh crypto read.
		_, _ = io.ReadFull(rand.Reader, b[:])
	}
	return "air-" + hex.EncodeToString(b[:])
}

func (s *Store) Insert(r AIRequest) error { return s.InsertBatch([]AIRequest{r}) }

func (s *Store) InsertBatch(rs []AIRequest) error {
	if len(rs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO ai_requests
		(id, ts, agent, iteration, image_name, image_tag, image_digest, provider, model,
		 input_tokens, output_tokens, cache_write_tokens, cache_read_tokens,
		 cost_usd, latency_ms, status, upstream_status, task_id, epic_id, group_id, group_name)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, r := range rs {
		// Reindexed transcripts can carry older RFC 3339 forms.
		ts, _ := store.NormalizeTimeValue(r.TS)
		if _, err := stmt.Exec(r.ID, ts, r.Agent, r.Iteration, r.ImageName, r.ImageTag,
			r.ImageDigest, r.Provider, r.Model, r.InputTokens, r.OutputTokens, r.CacheWriteTokens,
			r.CacheReadTokens, r.CostUSD, r.LatencyMs, r.Status, r.UpstreamStatus,
			nullStr(r.TaskID), nullStr(r.EpicID), nullStr(r.GroupID), nullStr(r.GroupName)); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteAll() error {
	_, err := s.db.Exec(`DELETE FROM ai_requests`)
	return err
}

type UsageFilter struct {
	Agent string
	Image string
	Since string // RFC 3339 time, inclusive lower bound
	Until string // RFC 3339 time, exclusive upper bound
	Group string // group snapshot id; UngroupedFilter selects NULL snapshots
}

const UngroupedFilter = "__ungrouped__"

type UsageRow struct {
	Agent            string
	ImageName        string
	GroupID          string
	GroupName        string
	Requests         int
	InputTokens      int
	OutputTokens     int
	CacheWriteTokens int
	CacheReadTokens  int
	CostUSD          float64
}

func (f UsageFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Agent != "" {
		conds = append(conds, "agent=?")
		args = append(args, f.Agent)
	}
	if f.Image != "" {
		conds = append(conds, "image_name=?")
		args = append(args, f.Image)
	}
	if f.Group == UngroupedFilter {
		conds = append(conds, "group_id IS NULL")
	} else if f.Group != "" {
		conds = append(conds, "group_id=?")
		args = append(args, f.Group)
	}
	// ts is store.TimeLayout text, so a bound in the same layout compares in
	// time order and the ts indexes serve the range.
	if f.Since != "" {
		since, _ := store.NormalizeTimeValue(f.Since)
		conds = append(conds, "ts>=?")
		args = append(args, since)
	}
	if f.Until != "" {
		until, _ := store.NormalizeTimeValue(f.Until)
		conds = append(conds, "ts<?")
		args = append(args, until)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

type rowQueryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (s *Store) Aggregate(f UsageFilter) ([]UsageRow, error) {
	return aggregate(s.db, f)
}

func aggregate(q rowQueryer, f UsageFilter) ([]UsageRow, error) {
	where, args := f.where()
	rows, err := q.Query(`SELECT agent, image_name, COALESCE(group_id,''), COALESCE(group_name,''), COUNT(*),
		COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(cache_read_tokens),0),
		COALESCE(SUM(cost_usd),0)
		FROM ai_requests`+where+`
		GROUP BY agent, image_name, group_id, group_name
		ORDER BY agent, image_name, group_id, group_name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.Agent, &r.ImageName, &r.GroupID, &r.GroupName, &r.Requests, &r.InputTokens, &r.OutputTokens,
			&r.CacheWriteTokens, &r.CacheReadTokens, &r.CostUSD); err != nil {
			return nil, err
		}
		r.CostUSD = roundCost(r.CostUSD)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RequestRow is one recent historical request projected for server Usage.
type RequestRow struct {
	ID               string
	TS               string
	Agent            string
	ImageName        string
	Provider         string
	Model            string
	InputTokens      int
	OutputTokens     int
	CacheWriteTokens int
	CacheReadTokens  int
	CostUSD          float64
	Status           string
	GroupID          string
	GroupName        string
}

const maxUsageRequests = 200

// Requests returns the newest matching request snapshots. The store owns the
// cap so every caller remains bounded even if it supplies a larger limit.
func (s *Store) Requests(f UsageFilter, limit int) ([]RequestRow, error) {
	return requests(s.db, f, limit)
}

func requests(q rowQueryer, f UsageFilter, limit int) ([]RequestRow, error) {
	if limit <= 0 || limit > maxUsageRequests {
		limit = maxUsageRequests
	}
	where, args := f.where()
	args = append(args, limit)
	rows, err := q.Query(`SELECT id, ts, agent, image_name, provider, model,
		input_tokens, output_tokens, cache_write_tokens, cache_read_tokens,
		cost_usd, status, COALESCE(group_id,''), COALESCE(group_name,'')
		FROM ai_requests`+where+`
		ORDER BY ts DESC, id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RequestRow{}
	for rows.Next() {
		var r RequestRow
		if err := rows.Scan(&r.ID, &r.TS, &r.Agent, &r.ImageName, &r.Provider, &r.Model,
			&r.InputTokens, &r.OutputTokens, &r.CacheWriteTokens, &r.CacheReadTokens,
			&r.CostUSD, &r.Status, &r.GroupID, &r.GroupName); err != nil {
			return nil, err
		}
		r.CostUSD = roundCost(r.CostUSD)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Report reads every server Usage projection from one SQLite transaction, so
// the aggregates, series, and recent requests share one WAL snapshot.
func (s *Store) Report(f UsageFilter, bucket string, limit int) ([]UsageRow, []SeriesRow, []RequestRow, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, nil, err
	}
	rollback := func(cause error) error {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			return errors.Join(cause, fmt.Errorf("rollback usage report: %w", rollbackErr))
		}
		return cause
	}

	rows, err := aggregate(tx, f)
	if err != nil {
		return nil, nil, nil, rollback(err)
	}
	if s.reportProjectionHook != nil {
		s.reportProjectionHook()
	}
	seriesRows, err := series(tx, f, bucket)
	if err != nil {
		return nil, nil, nil, rollback(err)
	}
	requestRows, err := requests(tx, f, limit)
	if err != nil {
		return nil, nil, nil, rollback(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, nil, rollback(err)
	}
	return rows, seriesRows, requestRows, nil
}

// ErrBadGroupBy / ErrBadBucket flag an unrecognized grouping key or series
// bucket so a REST layer can turn them into a 400 rather than a 500.
var (
	ErrBadGroupBy = errors.New("unknown group_by")
	ErrBadBucket  = errors.New("unknown bucket")
)

// GroupRow is one AggregateBy bucket: the grouped column value plus request
// count, the four token sums, and cost. Key is "" when the grouped column is
// SQL NULL (an untagged task/epic) — the caller decides how to label that.
type GroupRow struct {
	Key              string
	Requests         int
	InputTokens      int
	OutputTokens     int
	CacheWriteTokens int
	CacheReadTokens  int
	CostUSD          float64
}

// groupByColumn maps a public grouping key to its ai_requests column. The
// whitelist is the injection guard: only these four values ever reach the SQL.
func groupByColumn(groupBy string) (string, bool) {
	switch groupBy {
	case "iteration":
		return "iteration", true
	case "task":
		return "task_id", true
	case "epic":
		return "epic_id", true
	case "model":
		return "model", true
	}
	return "", false
}

// AggregateBy groups the filtered ai_requests by one column (iteration, task,
// epic, or model) and returns per-group request/token/cost sums. Task/epic keys
// come back as bare ids (or "" when NULL); title
// resolution is the caller's job.
func (s *Store) AggregateBy(f UsageFilter, groupBy string) ([]GroupRow, error) {
	col, ok := groupByColumn(groupBy)
	if !ok {
		return nil, ErrBadGroupBy
	}
	where, args := f.where()
	rows, err := s.db.Query(`SELECT COALESCE(`+col+`,''), COUNT(*),
		COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(cache_read_tokens),0),
		COALESCE(SUM(cost_usd),0)
		FROM ai_requests`+where+`
		GROUP BY `+col+` ORDER BY `+col, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupRow
	for rows.Next() {
		var r GroupRow
		if err := rows.Scan(&r.Key, &r.Requests, &r.InputTokens, &r.OutputTokens,
			&r.CacheWriteTokens, &r.CacheReadTokens, &r.CostUSD); err != nil {
			return nil, err
		}
		r.CostUSD = roundCost(r.CostUSD)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SeriesRow is one time bucket: its UTC start (RFC 3339), request count, total
// tokens (all four kinds summed), and cost.
type SeriesRow struct {
	BucketStart string
	Requests    int
	Tokens      int
	CostUSD     float64
}

// bucketSeconds maps a public bucket key to its width in seconds. Whitelisted so
// only a trusted integer is interpolated into the SQL time expression.
func bucketSeconds(bucket string) (int, bool) {
	switch bucket {
	case "5m":
		return 300, true
	case "15m":
		return 900, true
	case "1h":
		return 3600, true
	case "1d":
		return 86400, true
	}
	return 0, false
}

// Series buckets the filtered ai_requests into fixed UTC time windows. The
// unix epoch of ts is floored to the bucket width and formatted as a UTC
// RFC 3339 bucket start. Rows come back ordered by bucket start.
func (s *Store) Series(f UsageFilter, bucket string) ([]SeriesRow, error) {
	return series(s.db, f, bucket)
}

func series(q rowQueryer, f UsageFilter, bucket string) ([]SeriesRow, error) {
	secs, ok := bucketSeconds(bucket)
	if !ok {
		return nil, ErrBadBucket
	}
	where, args := f.where()
	floor := fmt.Sprintf("(unixepoch(ts)/%d)*%d", secs, secs)
	rows, err := q.Query(`SELECT strftime('%Y-%m-%dT%H:%M:%SZ', `+floor+`, 'unixepoch'),
		COUNT(*),
		COALESCE(SUM(input_tokens+output_tokens+cache_write_tokens+cache_read_tokens),0),
		COALESCE(SUM(cost_usd),0)
		FROM ai_requests`+where+`
		GROUP BY 1 ORDER BY 1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeriesRow
	for rows.Next() {
		var r SeriesRow
		if err := rows.Scan(&r.BucketStart, &r.Requests, &r.Tokens, &r.CostUSD); err != nil {
			return nil, err
		}
		r.CostUSD = roundCost(r.CostUSD)
		out = append(out, r)
	}
	return out, rows.Err()
}

// TaskUsageRow is one task's AI work by one agent: distinct iterations,
// request count, all four token kinds summed, cost, and the first and last
// request time in store.TimeLayout.
type TaskUsageRow struct {
	TaskKey    string
	Agent      string
	Iterations int
	Requests   int
	Tokens     int
	CostUSD    float64
	FirstTS    string
	LastTS     string
}

// TaskUsage groups the filtered, task-tagged ai_requests by task and agent.
// Untagged requests have no task to report on and are left out.
func (s *Store) TaskUsage(f UsageFilter) ([]TaskUsageRow, error) {
	return taskUsage(s.db, f)
}

// TaskUsageRows is TaskUsage in the rows of the module API (GET
// ai/usage/by-label): Value is the task key. Agent, Since and Until of q
// filter as in UsageFilter; the caller checks q.Label, which is task_id.
func (s *Store) TaskUsageRows(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	rows, err := s.TaskUsage(UsageFilter{Agent: q.Agent, Since: q.Since, Until: q.Until})
	if err != nil {
		return nil, err
	}
	out := make([]modproto.AIUsageRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, modproto.AIUsageRow{Value: r.TaskKey, Agent: r.Agent, Iterations: r.Iterations,
			Requests: r.Requests, Tokens: r.Tokens, CostUSD: r.CostUSD, FirstTS: r.FirstTS, LastTS: r.LastTS})
	}
	return out, nil
}

func taskUsage(q rowQueryer, f UsageFilter) ([]TaskUsageRow, error) {
	where, args := f.where()
	if where == "" {
		where = " WHERE task_id<>''"
	} else {
		where += " AND task_id<>''"
	}
	// The unary + keeps SQLite from scanning idx_ai_requests_agent_task whole
	// to group in index order instead of seeking the ts range.
	rows, err := q.Query(`SELECT task_id, agent, COUNT(DISTINCT iteration), COUNT(*),
		COALESCE(SUM(input_tokens+output_tokens+cache_write_tokens+cache_read_tokens),0),
		COALESCE(SUM(cost_usd),0), MIN(ts), MAX(ts)
		FROM ai_requests`+where+`
		GROUP BY +task_id, +agent ORDER BY task_id, agent`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskUsageRow
	for rows.Next() {
		var r TaskUsageRow
		if err := rows.Scan(&r.TaskKey, &r.Agent, &r.Iterations, &r.Requests, &r.Tokens,
			&r.CostUSD, &r.FirstTS, &r.LastTS); err != nil {
			return nil, err
		}
		r.CostUSD = roundCost(r.CostUSD)
		out = append(out, r)
	}
	return out, rows.Err()
}

// IterationUsage sums the tokens and cost recorded for one iteration. Used
// best-effort as OTel span attributes (spec §14); the authoritative accounting
// view is Aggregate/usage.
func (s *Store) IterationUsage(iteration string) (inTok, outTok int, costUSD float64, err error) {
	row := s.db.QueryRow(`SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		COALESCE(SUM(cost_usd),0) FROM ai_requests WHERE iteration=?`, iteration)
	if err = row.Scan(&inTok, &outTok, &costUSD); err != nil {
		return 0, 0, 0, err
	}
	return inTok, outTok, costUSD, nil
}

// GroupMembers verifies the provider snapshot against current agent lifetimes.
// The provider itself reads identities, so acquire no DB connection before RPC.
func (s *Store) GroupMembers(ctx context.Context) (map[string][]string, error) {
	snapshot, err := s.GroupServices.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	memberships := groups.Memberships(snapshot)
	rows, err := s.read.Query(`SELECT name, incarnation FROM agent_identities`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var m groupproto.Member
		if err := rows.Scan(&m.Name, &m.Incarnation); err != nil {
			return nil, err
		}
		if g := memberships[m]; g != "" {
			out[g] = append(out[g], m.Name)
		}
	}
	return out, rows.Err()
}

// RequestGroup supplies both historical labels and the members for a live
// spending check. An empty group is verified ungrouped, nil is unavailable.
type RequestGroup struct {
	ID, Name string
	Members  []string
}

func (s *Store) CurrentGroup(ctx context.Context, agent string) (*RequestGroup, error) {
	byGroup, err := s.GroupMembers(ctx)
	if err != nil {
		return nil, err
	}
	for name, members := range byGroup {
		if slices.Contains(members, agent) {
			return &RequestGroup{ID: name, Name: name, Members: members}, nil
		}
	}
	return &RequestGroup{}, nil
}

// GroupCostSince sums cost_usd over a group's members since a cutoff. An empty
// member list sums to zero (no rows), never an error.
func (s *Store) GroupCostSince(members []string, since time.Time) (float64, error) {
	if len(members) == 0 {
		return 0, nil
	}
	q := `SELECT COALESCE(SUM(cost_usd),0) FROM ai_requests WHERE ts>=? AND agent IN (`
	args := []any{store.FormatTime(since)}
	for i, m := range members {
		if i > 0 {
			q += ","
		}
		q += "?"
		args = append(args, m)
	}
	q += ")"
	var c float64
	err := s.db.QueryRow(q, args...).Scan(&c)
	return roundCost(c), err
}

// CostSince sums cost_usd for an agent (empty = all agents) since a cutoff.
func (s *Store) CostSince(agent string, since time.Time) (float64, error) {
	q, args := costSinceQuery(agent, since)
	var c float64
	err := s.db.QueryRow(q, args...).Scan(&c)
	return roundCost(c), err
}

func costSinceQuery(agent string, since time.Time) (string, []any) {
	q := `SELECT COALESCE(SUM(cost_usd),0) FROM ai_requests WHERE ts>=?`
	args := []any{store.FormatTime(since)}
	if agent != "" {
		q += ` AND agent=?`
		args = append(args, agent)
	}
	return q, args
}
