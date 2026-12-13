package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Reject overlapping operations instead of queuing an old request that could
// apply to a new installation. Never hold a host mutex across the work.
func (h *Host) reserveTasks(name string) (func(), error) {
	if !h.supervisedTasks(name) {
		return func() {}, nil
	}
	if !h.tasksChanging.CompareAndSwap(false, true) {
		return nil, errors.New("tasks lifecycle change in progress")
	}
	return func() { h.tasksChanging.Store(false) }, nil
}

func (h *Host) checkTasksPending(name string) error {
	if !h.supervisedTasks(name) {
		return nil
	}
	removed, err := h.cfg.Store.HasTombstone(name)
	if err != nil {
		return err
	}
	if removed {
		return errors.New("tasks removal pending; retry plugin rm tasks")
	}
	return nil
}

func (h *Host) checkTasksStart(rec Record) error {
	if err := h.checkTasksPending(rec.Name); err != nil {
		return err
	}
	current, ok, err := h.cfg.Store.Get(rec.Name)
	if err != nil {
		return err
	}
	if !ok || !current.Enabled || current.installationID != rec.installationID || current.Version != rec.Version {
		return ErrNotFound
	}
	return nil
}

// Process.Stop can return immediately after sending SIGKILL. Retain the
// wait signal even if the supervisor has finished and revoked the token.
func (h *Host) tasksExited() error {
	h.mu.Lock()
	done := h.tasksExit
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		default:
			return errors.New("previous Tasks process has not exited")
		}
	}
	return nil
}

func (h *Host) drainTasksInstallation(reason string) error {
	h.stopLife("tasks", reason, true)
	if err := h.awaitDrain("tasks"); err != nil {
		return err
	}
	return h.tasksExited()
}

func (h *Host) removeTasks(force bool) error {
	release, err := h.reserveTasks("tasks")
	if err != nil {
		return err
	}
	defer release()
	rec, ok, err := h.cfg.Store.Get("tasks")
	if err != nil {
		return err
	}
	if ok {
		if err := h.removeTasksInstallation(rec, force); err != nil {
			return err
		}
	}
	return h.cleanupTasks()
}

func (h *Host) removeTasksInstallation(rec Record, force bool) error {
	if err := h.verifyTasksOwner(rec); err != nil {
		return err
	}
	h.mu.Lock()
	rp := h.running[rec.Name]
	if rp == nil {
		rp = h.draining[rec.Name]
	}
	h.mu.Unlock()
	if rp != nil && rp.rec.installationID != rec.installationID {
		return errors.New("tasks installation changed")
	}
	// A supervisor can start or replace a child at any time. Check it
	// inside the reservation that also excludes enable and restart.
	if !force && rp != nil {
		return ErrRunning
	}
	if err := h.drainTasksInstallation(modproto.StopReasonDisable); err != nil {
		return err
	}
	unlock, err := h.lockTasksRemoval()
	if err != nil {
		return err
	}
	defer unlock()
	if err := h.cfg.Store.beginTasksRemoval(rec); err != nil {
		return err
	}
	h.withdraw(rec.Name)
	h.rebuildMailKinds()
	if err := os.RemoveAll(h.dir(rec.Name)); err != nil {
		return err
	}
	if err := h.tasksDirectoryGone(); err != nil {
		return err
	}
	return h.cfg.Store.finishTasksRemoval(rec)
}

// An earlier daemon's child need not be in our supervisor registry. Share
// the SDK's nonblocking flock through deletion, including in modules-off
// mode. Never recreate a directory on an interrupted removal.
func (h *Host) lockTasksRemoval() (func(), error) {
	for _, path := range []string{h.cfg.PluginsDir, h.dir("tasks"), h.workdir("tasks")} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return func() {}, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("invalid Tasks directory %s", path)
		}
	}
	lock, err := os.OpenFile(filepath.Join(h.workdir("tasks"), "module.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("tasks workdir lock: %w", err)
	}
	return func() { _ = lock.Close() }, nil
}

func (h *Host) tasksDirectoryGone() error {
	_, err := os.Lstat(h.dir("tasks"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("tasks installation directory still present")
}

// A tombstone and no remaining installation evidence authorize idempotent
// core cleanup only. File deletion always requires an installed owner.
func (h *Host) checkTasksRemoved() error {
	removed, err := h.cfg.Store.HasTombstone("tasks")
	if err != nil {
		return err
	}
	if !removed {
		return ErrNotFound
	}
	if err := h.tasksDirectoryGone(); err != nil {
		return err
	}
	return checkNoTasksOwner(h.cfg.Store.db)
}

func (h *Host) cleanupTasks() error {
	if err := h.checkTasksRemoved(); err != nil {
		return err
	}
	if h.cfg.OnModuleRemoved != nil {
		return h.cfg.OnModuleRemoved("tasks")
	}
	return nil
}

func (h *Host) checkTasksInstall(enable bool) error {
	rec, installed, err := h.cfg.Store.Get("tasks")
	if err != nil {
		return err
	}
	if installed {
		if err := h.checkTasksPending("tasks"); err != nil {
			return err
		}
		return h.verifyTasksOwner(rec)
	}
	removed, err := h.cfg.Store.HasTombstone("tasks")
	if err != nil {
		return err
	}
	if removed && enable {
		return h.cleanupTasks()
	}
	if removed {
		return ErrNotFound
	}
	if err := h.tasksDirectoryGone(); err != nil {
		return err
	}
	if err := checkNoTasksOwner(h.cfg.Store.db); err != nil {
		return err
	}
	return h.cfg.Store.checkNoTasksRegistrations()
}
