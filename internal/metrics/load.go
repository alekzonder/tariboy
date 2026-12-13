package metrics

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/assessment"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
)

// UnknownVersion is the image version of an iteration whose version no
// iterations row records.
const UnknownVersion = "unknown"

// imageVer identifies the image version an iteration ran on.
type imageVer struct{ name, version, ref, digest string }

func (v imageVer) key() string { return v.name + "\x00" + v.version }

// wfVer identifies a workflow version; name is "none" for no workflow.
type wfVer struct{ name, version, digest string }

func (v wfVer) key() string { return v.name + "\x00" + v.version }

var noWorkflow = wfVer{name: "none"}

// iterRow is the AI usage of one iteration of one agent for one task key.
type iterRow struct {
	iteration, agent, taskKey string
	start                     time.Time
	tokens                    MetricsTokens
	cost                      float64
	image                     imageVer
}

type visit struct {
	status, outcome, digest string
	entered, left           time.Time // left is zero for an open visit
	rejected                int64
}

type statusChange struct {
	status string
	at     time.Time
}

type taskRec struct {
	id                                     int64
	key, title, status, customer, wfDigest string
	startedAt, completedAt                 string
	visits                                 []visit
	changes                                []statusChange
	iters                                  []iterRow
	questions                              int64
	scores                                 map[string][]int64
}

// data holds the records and indexes used to calculate metrics.
type data struct {
	tasks     map[int64]*taskRec
	keys      map[string]int64 // current and old task keys
	workflows map[string]wfVer // by digest
}

func parseTime(s string) time.Time {
	t, err := store.ParseTime(s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// loadCore reads lifetime usage and latest scores in one snapshot. A report
// supplies the period's fallback map, even when empty. A single task needs
// the map from this snapshot instead.
func (r *Reader) loadCore(ctx context.Context, d *data, fallback map[string]string) error {
	if len(d.keys) == 0 {
		return nil
	}
	keys := slices.Collect(maps.Keys(d.keys))
	return r.read(ctx, func(tx *sql.Tx) error {
		usage, err := store.AIUsageByIteration(ctx, tx, modproto.AIUsageByIterationRequest{
			TaskKeys: keys, IncludeFallbackVersions: fallback == nil,
		})
		if err != nil {
			return err
		}
		if fallback == nil {
			fallback = usage.FallbackVersions
		}
		for _, row := range usage.Rows {
			if t := d.task(row.TaskKey); t != nil {
				t.iters = append(t.iters, iterationRow(row, fallback))
			}
		}
		return loadScores(ctx, tx, d, keys)
	})
}

func loadScores(ctx context.Context, tx *sql.Tx, d *data, keys []string) error {
	keyJSON, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.task_key, x.axis, x.score FROM assessments a JOIN assessment_axes x ON x.assessment_seq = a.seq
		WHERE x.verdict = 'scored' AND a.task_key IN (SELECT value FROM json_each(?)) AND `+assessment.IsLatest, string(keyJSON))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, axis string
		var score int64
		if err := rows.Scan(&key, &axis, &score); err != nil {
			return err
		}
		if t := d.task(key); t != nil {
			t.scores[axis] = append(t.scores[axis], score)
		}
	}
	return rows.Err()
}

func (d *data) task(key string) *taskRec {
	if id, ok := d.keys[key]; ok {
		return d.tasks[id]
	}
	return nil
}

func iterationRow(row modproto.AIUsageByIterationRow, fallback map[string]string) iterRow {
	return iterRow{
		iteration: row.Iteration, agent: row.Agent, taskKey: row.TaskKey,
		start: parseTime(row.StartedAt), cost: row.CostUSD,
		tokens: MetricsTokens{Input: row.InputTokens, Output: row.OutputTokens,
			CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens},
		image: imageVer{name: imageName(row.ImageRef), ref: row.ImageRef, digest: row.ImageDigest,
			version: cmp.Or(row.ImageVersion, fallback[row.ImageDigest], UnknownVersion)},
	}
}

// imageName strips the tag or digest from an image reference.
func imageName(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}
