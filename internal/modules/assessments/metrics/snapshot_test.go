package metrics

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/taskproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type metricsSnapshotFunc func(context.Context, taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error)

func (fn metricsSnapshotFunc) MetricsSnapshot(ctx context.Context, req taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
	return fn(ctx, req)
}

func TestTaskMetricsReadsSnapshotBeforeCore(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	db := openDB(t)
	snapshot := metricsSnapshotFunc(func(_ context.Context, req taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
		if req.Key != "DEV-1" || req.Since != "" || req.Until != "" || len(req.TaskKeys) != 0 {
			t.Fatalf("snapshot request = %+v", req)
		}
		exec(t, st.DB, `INSERT INTO ai_requests(id, ts, agent, iteration, input_tokens, status, task_id)
			VALUES ('snapshot-order', ?, 'alice', 'it-1', 9, 'ok', 'DEV-1')`, ts(1, 0, 0))
		if inUse := db.Stats().InUse; inUse != 0 {
			t.Fatalf("snapshot still running with %d assessment connections in use", inUse)
		}
		return taskproto.MetricsSnapshotResponse{
			Tasks: []taskproto.MetricsTaskSnapshot{{
				ID: 1, Key: "DEV-1", Aliases: []string{},
				Visits: []taskproto.MetricsVisit{}, Changes: []taskproto.MetricsStatusChange{},
			}},
			Workflows: []taskproto.MetricsWorkflowVersion{},
		}, nil
	})
	m, err := New(db, coreUsage(t, db, st.Reader()), snapshot, nil).Task(t.Context(), " DEV-1 ")
	if err != nil || m.Usage.Tokens.Input != 9 {
		t.Fatalf("metrics after snapshot = %+v, %v", m, err)
	}
}

func TestTaskMetricsNilProviderIsUnavailable(t *testing.T) {
	t.Parallel()
	_, err := New(nil, nil, nil, nil).Task(t.Context(), "DEV-1")
	var serviceErr *modproto.ServiceError
	if !errors.As(err, &serviceErr) || serviceErr.Status != 503 || serviceErr.Code != "module_unavailable" {
		t.Fatalf("nil provider returned %v", err)
	}
}

func TestTaskMetricsSnapshotLargeKeySet(t *testing.T) {
	t.Parallel()
	r := newFixture(t)
	provider := r.snapshots
	r.snapshots = metricsSnapshotFunc(func(ctx context.Context, req taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
		snapshot, err := provider.MetricsSnapshot(ctx, req)
		if err != nil {
			return taskproto.MetricsSnapshotResponse{}, err
		}
		aliases := make([]string, 33000)
		for i := range aliases {
			aliases[i] = fmt.Sprintf("OLD-%d", i+100)
		}
		snapshot.Tasks[0].Aliases = aliases
		return snapshot, nil
	})
	task, err := r.Task(t.Context(), "DEV-1")
	if err != nil || task.Usage.Iterations != 2 || task.Quality.Role.Count != 1 {
		t.Fatalf("large snapshot task = %+v, %v", task, err)
	}
}
