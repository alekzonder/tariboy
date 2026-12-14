package tasksmodule

import (
	"context"
	"database/sql/driver"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"modernc.org/sqlite"
)

// Sequential because the fixture sets environment variables. Only the child registers
// a SQLite function. It runs one edit and never returns from its barrier.
func TestPoolReferenceCrash(t *testing.T) {
	if phase := os.Getenv("POOL_CRASH_PHASE"); phase != "" {
		crashPoolEdit(t, phase)
		return
	}
	for _, phase := range []string{"reserved", "precommit", "committed", "released"} {
		t.Run(phase, func(t *testing.T) {
			h := protectedPool(t)
			h.crashAt(phase)
			h.open()
			member := "worker"
			if phase == "committed" || phase == "released" {
				member = "next"
			}
			checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_pool_members", member)
			checkSchemaRows(t, h.db.reader, "SELECT agent||':'||incarnation FROM pool_member_identities", member+":"+h.identity(member))
			tr := &referenceTrace{h: h}
			svc := h.privateService(h.poolClient(tr.wrap))
			tr.checkMembers(member)
			signals := 0
			svc.SetGoalSignal(func() { signals++ })
			bind := func(name string) {
				pool, err := svc.RebindAgentPool(t.Context(), tasks.CustomerActor("test"), "FIX", "devs", []string{name}, 3, "swap")
				if err != nil || pool.Revision != 4 || !slices.Equal(pool.Agents, []string{"next"}) {
					t.Fatalf("swap: %+v %v", pool, err)
				}
			}
			var patches []string
			switch phase {
			case "released":
				patches = []string{"confirm"}
			case "committed":
				patches = []string{"-worker"}
			default:
				checkSchemaRows(t, h.db.reader, "SELECT idempotency_key FROM task_idempotency WHERE action='rebind_agent_pool'")
				checkSchemaRows(t, h.db.reader, "SELECT kind FROM task_events WHERE kind='task.agent_pool_rebound'")
				bind("next")
				patches = []string{"-next", "+next", "-worker"}
				if signals != 1 {
					t.Fatalf("retry signals=%d", signals)
				}
			}
			signals = 0
			bind("worker") // same key, different body, stale revision
			if signals != 0 {
				t.Fatal("replay woke the worker")
			}
			tr.checkEdits(1, patches...)
			tr.checkMembers("next")
			checkSchemaRows(t, h.db.reader, "SELECT idempotency_key FROM task_idempotency WHERE action='rebind_agent_pool'", "swap")
			checkSchemaRows(t, h.db.reader, "SELECT kind FROM task_events WHERE kind='task.agent_pool_rebound'", "task.agent_pool_rebound")
		})
	}
}

func (h *privateFixture) crashAt(phase string) {
	t := h.t
	t.Helper()
	h.stop()
	// Pass an independent file identity and a local pipe for the two SQL
	// barriers. The child has no path or connection to the core database.
	file, err := os.Open(h.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, signal, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer signal.Close()
	api := moduleapi.New(h.apiConfig())
	t.Cleanup(api.StopOperations)
	tr := &referenceTrace{h: h}
	resume := make(chan struct{})
	defer func() {
		close(resume)
		// Inspect the whole trace under its lock before h.open replaces the database.
		if phase == "released" {
			tr.checkEdits(1, "confirm", "+next", "-worker")
		} else {
			tr.checkEdits(1, "confirm", "+next")
		}
	}()
	tr.afterPatch = func(p modproto.AgentReferencePatch) {
		if phase == "reserved" && len(p.Hold) > 0 || phase == "released" && len(p.Release) > 0 {
			// The core committed. Withhold the SDK reply until the process is gone.
			_, _ = signal.Write([]byte{1})
			<-resume
		}
	}
	servePoolSocket(t, h.env.Socket, tr.wrap(api))
	run := testutil.ShortDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestPoolReferenceCrash$")
	cmd.Env = []string{"HOME=" + t.TempDir(), "TARIBOY_BASE_DIR=" + t.TempDir(), "TARIBOY_RUNTIME_DIR=" + run, "TARIBOY_HTTP_ADDR=127.0.0.1:0",
		"POOL_CRASH_PHASE=" + phase, "POOL_WORKDIR=" + h.dir, "POOL_CORE=" + h.env.Socket, "POOL_TOKEN=" + h.env.Token}
	cmd.ExtraFiles = []*os.File{file, signal}
	cmd.Stderr, cmd.Stdout = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		kill := cmd.Process.Kill()
		err := cmd.Wait()
		if kill != nil || err == nil || cmd.ProcessState.Exited() {
			t.Errorf("crash helper kill=%v wait=%v", kill, err)
		}
	}()
	if err := reader.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(make([]byte, 1)); err != nil {
		t.Fatalf("missed %s barrier: %v", phase, err)
	}
	want := []string{"next", "worker"}
	if phase == "released" {
		want = want[:1]
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT agent FROM module_agent_references ORDER BY agent", want...)
}

func crashPoolEdit(t *testing.T, phase string) {
	file, signal := os.NewFile(3, "pair"), os.NewFile(4, "signal")
	expected, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	pause := func() {
		_, _ = signal.Write([]byte{1})
		select {}
	}
	if phase == "precommit" {
		if err := sqlite.RegisterScalarFunction("pause_pool_edit", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			pause()
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	dir := os.Getenv("POOL_WORKDIR")
	holdPrivateLockAt(t, dir, filepath.Join(os.Getenv("TARIBOY_RUNTIME_DIR"), "lock.sock"))
	db := openTestDatabase(t, dir)
	client := modkit.NewClient(os.Getenv("POOL_CORE"), os.Getenv("POOL_TOKEN"))
	svc := tasks.NewService(db.writer, "test", nil)
	verify := func(ctx context.Context) error {
		if !os.SameFile(expected, db.file) {
			return errors.New("wrong crash fixture file")
		}
		return ctx.Err()
	}
	if err := db.preparePoolReferences(t.Context(), svc, client, verify); err != nil {
		t.Fatal(err)
	}
	switch phase {
	case "precommit":
		if _, err := db.writer.Exec("CREATE TEMP TRIGGER pause_before_commit AFTER INSERT ON task_idempotency BEGIN SELECT pause_pool_edit(); END"); err != nil {
			t.Fatal(err)
		}
	case "committed":
		svc.SetGoalSignal(pause)
	}
	_, err = svc.RebindAgentPool(t.Context(), tasks.CustomerActor("test"), "FIX", "devs", []string{"next"}, 3, "swap")
	t.Fatalf("edit passed %s barrier: %v", phase, err)
}
