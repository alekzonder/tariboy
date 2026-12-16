package store_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func projectionTx(t *testing.T, seed string) *sql.Tx {
	t.Helper()
	st := storetest.Open(t)
	if _, err := st.DB.Exec(seed); err != nil {
		t.Fatal(err)
	}
	tx, err := st.Reader().BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func TestIterationImages(t *testing.T) {
	t.Parallel()
	tx := projectionTx(t, `INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
		VALUES ('one', 'alice', 'manual', 'done', '2026-01-01T00:00:00.000000000Z', 'dev:latest', '1', 'abc'),
		       ('two', 'bob', 'manual', 'done', '2026-01-01T00:00:00.000000000Z', '', '', '')`)
	one := modproto.IterationImage{ID: "one", Agent: "alice", ImageRef: "dev:latest", ImageVersion: "1", ImageDigest: "abc"}
	two := modproto.IterationImage{ID: "two", Agent: "bob"}
	for _, tc := range []struct {
		ids  []string
		want []modproto.IterationImage
	}{
		{[]string{"missing"}, []modproto.IterationImage{}},
		{[]string{"missing", "one"}, []modproto.IterationImage{one}},
		{[]string{"two", "one"}, []modproto.IterationImage{one, two}},
	} {
		got, err := store.IterationImages(t.Context(), tx, modproto.IterationImagesRequest{IDs: tc.ids})
		if err != nil || got.Rows == nil || len(got.Rows) != len(tc.want) {
			t.Fatalf("images for %v = %+v, %v", tc.ids, got, err)
		}
		for _, row := range tc.want {
			if !slices.Contains(got.Rows, row) {
				t.Errorf("images for %v missing %+v in %+v", tc.ids, row, got.Rows)
			}
		}
	}
}

func TestAIUsageByIteration(t *testing.T) {
	t.Parallel()
	const since = "2026-01-01T00:00:00.000000001Z"
	const until = "2026-01-01T00:00:00.000000003Z"
	tx := projectionTx(t, `INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
		VALUES ('it', 'alice', 'manual', 'done', '2025-12-31T23:59:59.000000000Z', 'dev:latest', '1', 'abc'),
		       ('other', 'bob', 'manual', 'done', '', 'dev:latest', '2', 'abc'),
		       ('no-version', 'bob', 'manual', 'done', '', '', '', 'def'),
		       ('no-digest', 'bob', 'manual', 'done', '', '', '3', '');
		INSERT INTO ai_requests(id, ts, agent, iteration, task_id, status, input_tokens, output_tokens, cache_write_tokens, cache_read_tokens, cost_usd, image_name, image_tag, image_digest)
		VALUES ('before', '2026-01-01T00:00:00.000000000Z', 'alice', 'it', 'OLD', 'ok', 10, 0, 0, 0, 0, '', '', ''),
		       ('null', '2026-01-01T00:00:00.000000001Z', 'alice', 'it', NULL, 'ok', 1, 0, 0, 0, 0, '', '', ''),
		       ('empty', '2026-01-01T00:00:00.000000001Z', 'alice', 'it', '', 'ok', 2, 0, 0, 0, 0, '', '', ''),
		       ('later', '2026-01-01T00:00:00.000000002Z', 'bob', 'gone', 'KEY', 'ok', 9007199254740992, 2, 3, 4, 0.000000001, 'dev', 'edge', 'abc'),
		       ('first', '2026-01-01T00:00:00.000000001Z', 'bob', 'gone', 'KEY', 'ok', 1, 1, 1, 1, 0, 'dev', 'edge', 'abc'),
		       ('until', '2026-01-01T00:00:00.000000003Z', 'alice', 'it', 'NEW', 'ok', 20, 0, 0, 0, 0, '', '', '')`)
	got, err := store.AIUsageByIteration(t.Context(), tx, modproto.AIUsageByIterationRequest{
		Since: since, Until: until, IncludeFallbackVersions: true,
	})
	if err != nil || !maps.Equal(got.FallbackVersions, map[string]string{"abc": "2"}) {
		t.Fatalf("fallback versions = %v, %v", got.FallbackVersions, err)
	}
	tagged := modproto.AIUsageByIterationRow{
		Iteration: "gone", Agent: "bob", TaskKey: "KEY", StartedAt: since,
		InputTokens: 9007199254740993, OutputTokens: 3, CacheWriteTokens: 4, CacheReadTokens: 5, CostUSD: 1e-9,
		ImageRef: "dev:edge", ImageDigest: "abc",
	}
	untagged := modproto.AIUsageByIterationRow{
		Iteration: "it", Agent: "alice", StartedAt: "2025-12-31T23:59:59.000000000Z",
		InputTokens: 1, ImageRef: "dev:latest", ImageVersion: "1", ImageDigest: "abc",
	}
	empty := untagged
	empty.InputTokens = 2
	if len(got.Rows) != 3 || !slices.Contains(got.Rows, tagged) || !slices.Contains(got.Rows, untagged) || !slices.Contains(got.Rows, empty) {
		t.Fatalf("period rows = %+v", got.Rows)
	}

	keys := make([]string, 33000)
	for i := range keys {
		keys[i] = fmt.Sprintf("TASK-%d", i)
	}
	keys[0], keys[len(keys)-1] = "KEY", "KEY"
	lifetime, err := store.AIUsageByIteration(t.Context(), tx, modproto.AIUsageByIterationRequest{TaskKeys: keys})
	if err != nil || lifetime.FallbackVersions != nil || !slices.Equal(lifetime.Rows, []modproto.AIUsageByIterationRow{tagged}) {
		t.Fatalf("lifetime usage = %+v, %v", lifetime, err)
	}
}

func TestAIUsageByIterationEmpty(t *testing.T) {
	t.Parallel()
	tx := projectionTx(t, "")
	for _, include := range []bool{false, true} {
		got, err := store.AIUsageByIteration(t.Context(), tx, modproto.AIUsageByIterationRequest{
			TaskKeys: []string{"missing"}, IncludeFallbackVersions: include,
		})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"rows":[]}`
		if include {
			want = `{"rows":[],"fallback_versions":{}}`
		}
		wire, err := json.Marshal(got)
		if err != nil || string(wire) != want {
			t.Fatalf("empty response = %s, %v, want %s", wire, err, want)
		}
	}
}
