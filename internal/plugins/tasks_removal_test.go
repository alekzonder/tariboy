package plugins

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// Stop can return after signalling a child whose Wait has not finished.
type retiringProcess struct {
	started, stopped, resume, done chan struct{}
}

func (p *retiringProcess) Start(SpawnSpec, io.Writer) (ProcHandle, error) {
	close(p.started)
	return p, nil
}
func (p *retiringProcess) Handshake() <-chan HandshakeResult { return nil }
func (p *retiringProcess) Done() <-chan struct{}             { return p.done }
func (p *retiringProcess) Pid() int                          { return 0 }
func (p *retiringProcess) Stop(time.Duration) error {
	close(p.stopped)
	<-p.resume
	return nil
}

func TestTasksRemovalDrain(t *testing.T) {
	t.Parallel()
	p := &retiringProcess{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	deadline := make(chan time.Time, 1)
	h := moduleHost(t, func(c *HostConfig) {
		c.Runner = p
		c.DrainAfter = func(time.Duration) <-chan time.Time { return deadline }
	})
	resume := sync.OnceFunc(func() { close(p.resume) })
	exit := sync.OnceFunc(func() { close(p.done) })
	defer exit()
	defer resume()
	launch := testTasksLaunch(t)
	if enabled, err := h.PrepareTasks(t.Context(), launch); err != nil || !enabled {
		t.Fatal(err)
	}
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("not started")
	}
	if err := h.RemoveForOperator("tasks", false); err != ErrRunning {
		t.Fatalf("remove before handshake = %v, want force requirement", err)
	}
	rec, _, err := h.cfg.Store.Get("tasks")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.cfg.Store.db.Exec("INSERT INTO module_agent_reference_versions VALUES('tasks','0123456789abcdef0123456789abcdef')"); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- h.Remove("tasks") }()
	select {
	case <-p.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped")
	}
	go func() { result <- h.Start(rec) }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("started during removal")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("start queued behind pending removal")
	}
	if _, err := h.Enable("tasks"); err == nil {
		t.Fatal("enabled during removal")
	}
	if _, err := h.Disable("tasks"); err == nil {
		t.Fatal("disabled during removal")
	}
	if err := h.Restart("tasks"); err == nil {
		t.Fatal("restarted during removal")
	}
	if _, err := h.EnsureBundled(launch.Source.Executable, launch.Source.Manifest); err == nil {
		t.Fatal("installed during removal")
	}
	if err := h.Remove("tasks"); err == nil {
		t.Fatal("overlapping removal succeeded")
	}
	timeout := func() {
		t.Helper()
		select {
		case deadline <- time.Now():
		default:
		}
		select {
		case err := <-result:
			if err == nil {
				t.Fatal("removed without confirmed drain")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("missed deadline")
		}
		if _, err := os.Stat(h.dir("tasks")); err != nil {
			t.Fatal(err)
		}
		var version string
		err := h.cfg.Store.db.QueryRow("SELECT version FROM module_agent_reference_versions WHERE module='tasks'").Scan(&version)
		if err != nil || version == "" {
			t.Fatal("lost reference version", err)
		}
		if removed, err := h.cfg.Store.HasTombstone("tasks"); err != nil || removed {
			t.Fatal("tombstoned before drain", err)
		}
	}
	timeout()
	go func() { result <- h.Remove("tasks") }()
	timeout()
	resume()
	if !testutil.WaitFor(5*time.Second, func() bool { return h.cfg.Tokens.Count() == 0 }) {
		t.Fatal("token still active")
	}
	go func() { result <- h.Remove("tasks") }()
	timeout()
	exit()
	if err := h.Remove("tasks"); err != nil {
		t.Fatal(err)
	}
}

func TestTasksRemovalSurvivor(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	if enabled, err := h.PrepareTasks(t.Context(), launch); err != nil || !enabled {
		t.Fatal(err)
	}
	if _, err := h.Disable("tasks"); err != nil {
		t.Fatal(err)
	}
	if h.serving["tasks"] != nil {
		t.Fatal("disable before launch left Tasks announced")
	}
	if err := os.MkdirAll(h.workdir("tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(h.workdir("tasks"), "module.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	cfg := h.cfg
	cfg.ModulesOff = true
	off := NewHost(cfg)
	defer off.StopAll()
	if _, err := off.PrepareTasks(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
	if err := off.Remove("tasks"); err == nil {
		t.Fatal("removed while workdir locked")
	}
	if _, err := os.Stat(lock.Name()); err != nil {
		t.Fatal(err)
	}
	// A parallel test's fork can retain the open file until exec.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := off.Remove("tasks"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h.dir("tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := off.Remove("tasks"); err == nil {
		t.Fatal("tombstone authorized deletion")
	}
	if _, err := os.Stat(h.dir("tasks")); err != nil {
		t.Fatal(err)
	}
	if err := off.checkNameFree("tasks"); err == nil {
		t.Fatal("admitted external installation")
	}
}

func TestTasksRemovalReinstall(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	if enabled, err := h.PrepareTasks(t.Context(), launch); err != nil || !enabled {
		t.Fatal(err)
	}
	if err := h.Remove("tasks"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.cfg.Store.db.Exec(`CREATE TRIGGER reject BEFORE DELETE ON plugin_tombstones BEGIN SELECT RAISE(FAIL,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Enable("tasks"); err == nil {
		t.Fatal("enabled without clearing tombstone")
	}
	if _, found, err := h.cfg.Store.Get("tasks"); err != nil || found {
		t.Fatal("failed activation committed record", err)
	}
	if removed, err := h.cfg.Store.HasTombstone("tasks"); err != nil || !removed {
		t.Fatal("failed activation cleared tombstone", err)
	}
	if _, err := h.cfg.Store.db.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Enable("tasks"); err != nil {
		t.Fatal(err)
	}
}

func TestTasksRemovalEvidence(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		"INSERT INTO module_agent_reference_versions VALUES('tasks','0123456789abcdef0123456789abcdef')",
		"INSERT INTO mail_addresses VALUES('queue:OLD','tasks','now')",
		"INSERT OR REPLACE INTO mail_address_cursors VALUES('tasks',0)",
		"INSERT OR REPLACE INTO mail_address_cursors VALUES('tasks',1)",
		"INSERT INTO ai_limits VALUES('tasks','budget','task_id',1,'limited','one',1,'digest')",
	} {
		h := moduleHost(t, nil)
		if _, err := h.cfg.Store.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
		if enabled, err := h.PrepareTasks(t.Context(), testTasksLaunch(t)); err != nil || enabled {
			t.Fatalf("installed over %s: %v", sql, err)
		}
		if _, err := h.Enable("tasks"); err == nil {
			t.Fatalf("enabled over %s", sql)
		}
	}
}

func TestTasksRemovalWrongOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ query, want string }{
		{"UPDATE plugins SET bundled=0", "unverified Tasks installation"},
		{"UPDATE plugins SET installation_id=''", "unverified Tasks installation"},
		{"UPDATE plugins SET protocol_version=1", "unverified Tasks installation"},
		{"UPDATE plugin_active_versions SET version='other'", "inactive Tasks record"},
	} {
		h := moduleHost(t, nil)
		if enabled, err := h.PrepareTasks(t.Context(), testTasksLaunch(t)); err != nil || !enabled {
			t.Fatal(err)
		}
		if _, err := h.cfg.Store.db.Exec(tc.query); err != nil {
			t.Fatal(err)
		}
		if err := h.Remove("tasks"); err == nil || err.Error() != tc.want {
			t.Fatalf("remove after %s = %v, want %q", tc.query, err, tc.want)
		}
		if _, err := os.Stat(h.dir("tasks")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTasksRemovalMarkerRepair(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if enabled, err := h.PrepareTasks(t.Context(), testTasksLaunch(t)); err != nil || !enabled {
		t.Fatal(err)
	}
	if _, err := h.Disable("tasks"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(h.dir("tasks")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.cfg.Store.db.Exec("DROP TABLE plugin_tombstones"); err != nil {
		t.Fatal(err)
	}
	_ = h.Prepare(t.Context())
	if _, err := os.Lstat(h.dir("tasks")); !os.IsNotExist(err) {
		t.Fatal("created marker despite unreadable removal state", err)
	}
}
