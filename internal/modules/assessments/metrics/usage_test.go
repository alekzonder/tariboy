package metrics

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/taskproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func openDB(t testing.TB) *sql.DB {
	t.Helper()
	db, err := assessment.OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type usageFunc func(context.Context, modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error)

func (fn usageFunc) AIUsageByIteration(ctx context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
	return fn(ctx, req)
}

func coreUsage(t testing.TB, db, core *sql.DB) Usage {
	t.Helper()
	return usageFunc(func(ctx context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
		if db.Stats().InUse != 0 {
			t.Fatal("assessment DB in use during usage read")
		}
		tx, err := core.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return store.AIUsageByIteration(ctx, tx, req)
	})
}

func TestReportSkipsLifetimeAndScoresWithoutKeys(t *testing.T) {
	t.Parallel()
	db := openDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	usage := usageFunc(func(_ context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
		if len(req.TaskKeys) != 0 || !req.IncludeFallbackVersions || req.Since == "" {
			t.Fatalf("unexpected lifetime read: %+v", req)
		}
		return modproto.AIUsageByIterationResponse{Rows: []modproto.AIUsageByIterationRow{{InputTokens: 1<<53 + 1}}, FallbackVersions: map[string]string{}}, nil
	})
	snapshots := metricsSnapshotFunc(func(context.Context, taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
		return taskproto.MetricsSnapshotResponse{Tasks: []taskproto.MetricsTaskSnapshot{}, Workflows: []taskproto.MetricsWorkflowVersion{}}, nil
	})
	report, err := New(db, usage, snapshots, nil).Report(t.Context(), period())
	if err != nil || report.Total.Usage.Tokens.Input != 1<<53+1 {
		t.Fatalf("empty snapshot report = %+v, %v", report, err)
	}
}

func TestReportPropagatesReadFailures(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"period", "snapshot", "incomplete", "lifetime", "scores"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			r := newFixture(t)
			original := r.usage
			fail := modproto.ModuleUnavailable("core")
			r.usage = usageFunc(func(ctx context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
				if failure == "period" && req.Since != "" || failure == "lifetime" && len(req.TaskKeys) > 0 {
					return modproto.AIUsageByIterationResponse{}, fail
				}
				return original.AIUsageByIteration(ctx, req)
			})
			switch failure {
			case "snapshot", "incomplete":
				r.snapshots = metricsSnapshotFunc(func(context.Context, taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
					if failure == "snapshot" {
						return taskproto.MetricsSnapshotResponse{}, &modproto.ServiceError{Status: 503, Code: "other_failure", Msg: "other service failure"}
					}
					return taskproto.MetricsSnapshotResponse{}, nil
				})
			case "scores":
				if err := r.db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			report, err := r.Report(t.Context(), period())
			if err == nil || report.Since != "" {
				t.Fatalf("partial report = %+v, %v", report, err)
			}
			if (failure == "period" || failure == "lifetime") && !errors.Is(err, fail) {
				t.Fatalf("usage read = %v", err)
			}
		})
	}
}
