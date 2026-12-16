package modkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another process holds <workdir>/module.lock, so a second
// instance of the module must not start.
var ErrLocked = errors.New("modkit: another instance of the module holds the workdir lock")

// lockWorkdir takes a non-blocking exclusive flock on <workdir>/module.lock.
// The lock lives as long as the returned unlock function is not called, and
// the kernel drops it when the process dies.
func lockWorkdir(workdir string) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(workdir, "module.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return func() { _ = f.Close() }, nil
}
