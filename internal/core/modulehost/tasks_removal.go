package modulehost

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/internal/bundled"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Reject overlapping operations instead of queuing an old request that could
// apply to a new installation. Never hold a host mutex across the work.
func (h *Host) reserveSupervised(name string) (func(), error) {
	p := h.supervised[name]
	if p == nil {
		return func() {}, nil
	}
	if !p.changing.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("%s lifecycle change in progress", name)
	}
	return func() { p.changing.Store(false) }, nil
}

func (h *Host) checkRemovalPending(name string) error {
	if h.supervised[name] == nil {
		return nil
	}
	removed, err := h.cfg.Store.HasTombstone(name)
	if err != nil {
		return err
	}
	if removed {
		return fmt.Errorf("%s removal pending; retry module rm %s", name, name)
	}
	return nil
}

// The record can predate our lifecycle reservation. Recheck before writing
// a marker or starting a supervisor on behalf of this installation.
func (h *Host) checkCurrentRecord(rec Record) error {
	if bundled.ReservedName(rec.Name) && h.supervised[rec.Name] == nil {
		return permissionDenied(rec.Name, "reserved "+rec.Name+" name")
	}
	if err := h.checkRemovalPending(rec.Name); err != nil {
		return err
	}
	current, ok, err := h.cfg.Store.Get(rec.Name)
	if err != nil {
		return err
	}
	if !ok || current.Enabled != rec.Enabled || current.installationID != rec.installationID || current.Version != rec.Version ||
		current.manifestHash != rec.manifestHash || current.grants != rec.grants || current.Bundled != rec.Bundled {
		return ErrNotFound
	}
	return nil
}

// Process.Stop can return immediately after sending SIGKILL. Retain the
// wait signal even if the supervisor has finished and revoked the token.
func (h *Host) processExited(name string) error {
	h.mu.Lock()
	done := h.supervised[name].exit
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		default:
			return fmt.Errorf("previous %s process has not exited", supervisedLabel(name))
		}
	}
	return nil
}

func (h *Host) drainInstallation(name, reason string) error {
	h.stopLife(name, reason, true)
	if err := h.awaitDrain(name); err != nil {
		return err
	}
	return h.processExited(name)
}

func (h *Host) removeSupervised(name string, force bool) error {
	release, err := h.reserveSupervised(name)
	if err != nil {
		return err
	}
	defer release()
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if ok {
		if err := h.removeSupervisedInstallation(rec, force); err != nil {
			return err
		}
	}
	return h.cleanupSupervised(name)
}

func (h *Host) removeSupervisedInstallation(rec Record, force bool) error {
	if err := h.verifySupervisedOwner(rec); err != nil {
		return err
	}
	h.mu.Lock()
	rp := h.running[rec.Name]
	if rp == nil {
		rp = h.draining[rec.Name]
	}
	h.mu.Unlock()
	if rp != nil && rp.rec.installationID != rec.installationID {
		return fmt.Errorf("%s installation changed", rec.Name)
	}
	// A supervisor can start or replace a child at any time. Check it
	// inside the reservation that also excludes enable and restart.
	if !force && rp != nil {
		return ErrRunning
	}
	if err := h.drainInstallation(rec.Name, modproto.StopReasonDisable); err != nil {
		return err
	}
	unlock, err := h.lockRemoval(rec.Name)
	if err != nil {
		return err
	}
	defer unlock()
	if err := h.cfg.Store.beginSupervisedRemoval(rec); err != nil {
		return err
	}
	h.withdraw(rec.Name)
	h.rebuildMailKinds()
	if err := os.RemoveAll(h.dir(rec.Name)); err != nil {
		return err
	}
	if err := h.directoryGone(rec.Name); err != nil {
		return err
	}
	return h.cfg.Store.finishSupervisedRemoval(rec)
}

// An earlier daemon's child need not be in our supervisor registry. Share
// the SDK's nonblocking flock through deletion, including in modules-off
// mode. Never recreate a directory on an interrupted removal.
func (h *Host) lockRemoval(name string) (func(), error) {
	for _, path := range []string{h.cfg.ModulesDir, h.dir(name), h.workdir(name)} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return func() {}, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("invalid %s directory %s", supervisedLabel(name), path)
		}
	}
	lock, err := os.OpenFile(filepath.Join(h.workdir(name), "module.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("%s workdir lock: %w", name, err)
	}
	return func() { _ = lock.Close() }, nil
}

func (h *Host) directoryGone(name string) error {
	_, err := os.Lstat(h.dir(name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s installation directory still present", name)
}

// A tombstone and no remaining installation evidence authorize idempotent
// core cleanup only. File deletion always requires an installed owner.
func (h *Host) checkSupervisedRemoved(name string) error {
	removed, err := h.cfg.Store.HasTombstone(name)
	if err != nil {
		return err
	}
	if !removed {
		return ErrNotFound
	}
	if err := h.directoryGone(name); err != nil {
		return err
	}
	return checkNoSupervisedOwner(h.cfg.Store.db, name)
}

func (h *Host) cleanupSupervised(name string) error {
	if err := h.checkSupervisedRemoved(name); err != nil {
		return err
	}
	if bundled.OwnsRegistrations(name) && h.cfg.OnModuleRemoved != nil {
		return h.cfg.OnModuleRemoved(name)
	}
	return nil
}

func (h *Host) checkSupervisedInstall(name string, enable bool) error {
	rec, installed, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if installed {
		if err := h.checkRemovalPending(name); err != nil {
			return err
		}
		return h.verifySupervisedOwner(rec)
	}
	removed, err := h.cfg.Store.HasTombstone(name)
	if err != nil {
		return err
	}
	if removed && enable {
		return h.cleanupSupervised(name)
	}
	if removed {
		return ErrNotFound
	}
	if err := h.directoryGone(name); err != nil {
		return err
	}
	if err := checkNoSupervisedOwner(h.cfg.Store.db, name); err != nil {
		return err
	}
	if bundled.OwnsRegistrations(name) {
		return h.cfg.Store.checkNoRegistrations(name)
	}
	return nil
}
