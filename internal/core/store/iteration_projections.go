package store

import (
	"context"
	"database/sql"
	"encoding/json"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// IterationImages returns only the requested iterations that still exist.
func IterationImages(ctx context.Context, tx *sql.Tx, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
	ids, err := json.Marshal(req.IDs)
	if err != nil {
		return modproto.IterationImagesResponse{}, err
	}
	out := modproto.IterationImagesResponse{Rows: []modproto.IterationImage{}}
	err = readProjectionRows(ctx, tx, `SELECT id, agent, image_ref, image_version, image_digest FROM iterations
		WHERE id IN (SELECT value FROM json_each(?))`, []any{string(ids)}, func(r *sql.Rows) error {
		var row modproto.IterationImage
		if err := r.Scan(&row.ID, &row.Agent, &row.ImageRef, &row.ImageVersion, &row.ImageDigest); err != nil {
			return err
		}
		out.Rows = append(out.Rows, row)
		return nil
	})
	if err != nil {
		return modproto.IterationImagesResponse{}, err
	}
	return out, nil
}

// AIUsageByIteration groups by the stored task_id, so NULL and empty labels
// stay distinct even though both are reported as an empty key.
func AIUsageByIteration(ctx context.Context, tx *sql.Tx, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
	cond, args := `a.ts >= ? AND a.ts < ?`, []any{req.Since, req.Until}
	if len(req.TaskKeys) > 0 {
		keys, err := json.Marshal(req.TaskKeys)
		if err != nil {
			return modproto.AIUsageByIterationResponse{}, err
		}
		cond, args = `a.task_id IN (SELECT value FROM json_each(?))`, []any{string(keys)}
	}

	out := modproto.AIUsageByIterationResponse{Rows: []modproto.AIUsageByIterationRow{}}
	err := readProjectionRows(ctx, tx, `SELECT a.iteration, a.agent, COALESCE(a.task_id, ''), COALESCE(NULLIF(i.started_at, ''), MIN(a.ts)),
			SUM(a.input_tokens), SUM(a.output_tokens), SUM(a.cache_write_tokens), SUM(a.cache_read_tokens), SUM(a.cost_usd),
			MAX(a.image_name), MAX(a.image_tag), MAX(a.image_digest),
			COALESCE(i.image_ref, ''), COALESCE(i.image_version, ''), COALESCE(i.image_digest, '')
		FROM ai_requests a LEFT JOIN iterations i ON i.id = a.iteration
		WHERE `+cond+` GROUP BY a.iteration, a.agent, a.task_id`, args, func(r *sql.Rows) error {
		var row modproto.AIUsageByIterationRow
		var aiName, aiTag, aiDigest string
		if err := r.Scan(&row.Iteration, &row.Agent, &row.TaskKey, &row.StartedAt,
			&row.InputTokens, &row.OutputTokens, &row.CacheWriteTokens, &row.CacheReadTokens, &row.CostUSD,
			&aiName, &aiTag, &aiDigest, &row.ImageRef, &row.ImageVersion, &row.ImageDigest); err != nil {
			return err
		}
		if row.ImageRef == "" {
			row.ImageRef, row.ImageDigest, row.ImageVersion = aiName, aiDigest, ""
			if aiTag != "" {
				row.ImageRef += ":" + aiTag
			}
		}
		out.Rows = append(out.Rows, row)
		return nil
	})
	if err != nil {
		return modproto.AIUsageByIterationResponse{}, err
	}
	if req.IncludeFallbackVersions {
		out.FallbackVersions, err = loadFallbackVersions(ctx, tx)
		if err != nil {
			return modproto.AIUsageByIterationResponse{}, err
		}
	}
	return out, nil
}

func readProjectionRows(ctx context.Context, tx *sql.Tx, q string, args []any, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// loadFallbackVersions maps an image digest to the version an iterations
// row recorded for it: the version of an iteration whose row retention
// removed.
func loadFallbackVersions(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	out := map[string]string{}
	err := readProjectionRows(ctx, tx, `SELECT image_digest, MAX(image_version) FROM iterations
		WHERE image_digest <> '' AND image_version <> '' GROUP BY image_digest`, nil, func(r *sql.Rows) error {
		var digest, version string
		if err := r.Scan(&digest, &version); err != nil {
			return err
		}
		out[digest] = version
		return nil
	})
	return out, err
}
