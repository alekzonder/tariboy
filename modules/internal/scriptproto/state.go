package scriptproto

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// maxScriptStateBytes bounds what a probe reads: the wrapper writes one short
// JSON object.
const maxScriptStateBytes = 4096

// CreateState creates a run's state file and takes its exclusive lock.
// The caller passes the file to the script-run wrapper, which keeps the lock
// until it exits, and then closes its own copy.
func CreateState(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock script state: %w", err)
	}
	return f, nil
}

// OpenState opens a regular state file without following a symlink. It returns
// nil on absence. The caller must close the file even when the writer still
// holds the lock, in which case only a complete prefix may be read.
func OpenState(path string) (*os.File, bool, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("open script state: %w", err)
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, false, errors.New("script state is not a regular file")
	}
	if err := unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return f, true, nil
	} else if err != nil {
		f.Close()
		return nil, false, fmt.Errorf("lock script state: %w", err)
	}
	return f, false, nil
}

// ProbeState tells whether a run's wrapper still lives. A held lock
// means it does; a free lock with a result means the run ended with it; a
// free lock without one, or no file, means the process is lost. The pid takes
// no part, so a reused pid never looks like a live run.
func ProbeState(path string) (alive bool, state *ScriptState, err error) {
	f, held, err := OpenState(path)
	if f == nil {
		return false, nil, err
	}
	defer f.Close()
	if held {
		return true, nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxScriptStateBytes))
	if err != nil {
		return false, nil, err
	}
	var result ScriptState
	if json.Unmarshal(raw, &result) != nil || !result.Finished() {
		return false, nil, nil
	}
	return false, &result, nil
}

// StatePath is the state file of the run whose log is logPath.
func StatePath(logPath string) string {
	return strings.TrimSuffix(logPath, ".log") + ".state"
}
