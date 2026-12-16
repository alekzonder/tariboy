package tasksmodule

import (
	"context"
	"database/sql/driver"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"modernc.org/sqlite"
)

// A fresh process owns only the private database and reaches the live test
// core through its authenticated socket. Exit at the barrier without cleanup.
func TestGoalRecoveryCrash(t *testing.T) {
	if phase := os.Getenv("GOAL_CRASH_PHASE"); phase != "" {
		crashGoalRuntime(t, phase)
		return
	}
	for _, phase := range []string{"owner", "end", "cursor", "send"} {
		t.Run(phase, func(t *testing.T) {
			h := newPrivateFixture(t)
			h.seedRecovery()
			if phase == "send" {
				seedIteration(t, h.core, "finished", agent.IterationHarnessError, goalNow.Add(-time.Minute))
			}
			var audits atomic.Int32
			env := h.recoveryCore(nil, &audits)
			h.stop()
			file, err := os.Open(h.db.path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGoalRecoveryCrash$")
			cmd.Env = []string{"HOME=" + t.TempDir(), "TARIBOY_BASE_DIR=" + t.TempDir(), "TARIBOY_RUNTIME_DIR=" + testutil.ShortDir(t), "TARIBOY_HTTP_ADDR=127.0.0.1:0", "GOAL_CRASH_PHASE=" + phase, "GOAL_WORKDIR=" + h.dir, "GOAL_CORE=" + env.Socket, "GOAL_TOKEN=" + env.Token}
			cmd.ExtraFiles = []*os.File{file}
			out, err := cmd.CombinedOutput()
			if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 29 {
				t.Fatalf("missed %s barrier: %v %s", phase, err, out)
			}
			h.open()
			h.checkTransition(9, "T-2", transitionTime)
			if phase == "cursor" || phase == "send" {
				checkSchemaRows(t, h.db.reader, recoveryEvidence, "1:finished")
			}
			if phase == "send" {
				checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
			}
			r := h.recoveryRuntime(env)
			r.iterationEvents.setLifetime(t.Context())
			drain(t, r.iterationEvents)
			if err := r.publisher.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := r.goal.Reconcile(ctx, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
			checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "1")
			checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
			h.checkTransition(9, "T-2", modkit.FormatTime(goalNow))
			if audits.Load() != 0 {
				t.Fatal("audit without a committed retry mark")
			}
		})
	}
}

func crashGoalRuntime(t *testing.T, phase string) {
	file := os.NewFile(3, "pair")
	expected, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if phase == "send" {
		if err := sqlite.RegisterScalarFunction("crash_goal", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(29)
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	dir := os.Getenv("GOAL_WORKDIR")
	holdPrivateLockAt(t, dir, filepath.Join(os.Getenv("TARIBOY_RUNTIME_DIR"), "lock.sock"))
	h := &privateFixture{t: t, dir: dir, db: openTestDatabase(t, dir)}
	h.verifyPair = func(ctx context.Context) error {
		if !os.SameFile(expected, h.db.file) {
			return errors.New("wrong crash fixture")
		}
		return ctx.Err()
	}
	r := h.recoveryRuntime(modulehost.EmbeddedEnv{Socket: os.Getenv("GOAL_CORE"), Token: os.Getenv("GOAL_TOKEN")})
	r.iterationEvents.setLifetime(t.Context())
	p := r.iterationEvents
	switch phase {
	case "owner":
		core := p.Core
		p.Core = recoveryEvents{core, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
			if len(types) > 1 {
				os.Exit(29)
			}
			return core.Events(ctx, after, types, wait)
		}}
	case "end":
		end := p.End
		p.End = func(ctx context.Context, e tasks.IterationEnd) error {
			if err := end(ctx, e); err != nil {
				return err
			}
			os.Exit(29)
			return nil
		}
	case "send":
		h.privateExec("CREATE TEMP TRIGGER crash_mark BEFORE UPDATE OF last_delivery_at ON task_agent_goals BEGIN SELECT crash_goal(); END")
	}
	drain(t, p)
	if phase == "cursor" {
		os.Exit(29)
	}
	if err := r.publisher.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("passed %s barrier: %v", phase, r.goal.Reconcile(t.Context(), "", ""))
}
