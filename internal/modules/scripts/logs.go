package scripts

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/internal/scriptproto"
)

// maxLogBytes bounds the tail LogScriptRun returns.
const maxLogBytes = 64 * 1024

// errLogOutside is the error of a log path outside the agent's scripts
// directory.
var errLogOutside = errors.New("script log path is outside the agent scripts directory")

// scriptLogLocation returns the scripts directory of agentName that holds
// logPath, and logPath made absolute. The module knows no agents directory, so
// the check is by shape: a log lives directly in <agent dir>/scripts, and an
// agent directory is named after its agent.
func scriptLogLocation(agentName, logPath string) (string, string, error) {
	if logPath == "" {
		return "", "", errLogOutside
	}
	path, err := filepath.Abs(logPath)
	if err != nil {
		return "", "", err
	}
	root := filepath.Dir(path)
	if filepath.Base(root) != "scripts" || filepath.Base(filepath.Dir(root)) != agentName {
		return "", "", errLogOutside
	}
	return root, path, nil
}

// openScriptLog opens the log of one of the agent's runs without following a
// link out of the scripts directory.
func (s *Supervisor) openScriptLog(agentName, runID string) (*os.File, string, error) {
	run, err := s.GetScriptRun(agentName, runID)
	if err != nil {
		return nil, "", err
	}
	if run.LogPath == "" {
		return nil, "", ErrNotFound
	}
	root, path, err := scriptLogLocation(agentName, run.LogPath)
	if err != nil {
		return nil, "", err
	}
	dir, err := s.openLogRoot(root)
	if err != nil {
		return nil, "", err
	}
	defer dir.Close()
	filename := filepath.Base(path)
	if info, err := dir.Lstat(filename); os.IsNotExist(err) {
		return nil, "", ErrNotFound
	} else if err != nil {
		return nil, "", err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", errLogNotOwnerOnly
	}
	file, err := dir.OpenFile(filename, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, "", err
	}
	stat, _ := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || stat == nil || stat.Nlink != 1 {
		file.Close()
		return nil, "", errLogNotOwnerOnly
	}
	return file, filename, nil
}

// errLogNotOwnerOnly is the refusal of a log that is not a plain file of the
// agent's scripts directory.
var errLogNotOwnerOnly = errors.New("script log is not a regular owner-only file")

// openLogRoot opens the scripts directory root, which must be a real
// directory: the directory opened must be the one checked, so a swap for a
// symlink in between is refused.
func (s *Supervisor) openLogRoot(root string) (*os.Root, error) {
	checked, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !checked.IsDir() {
		return nil, errLogNotOwnerOnly
	}
	if s.beforeLogRootOpen != nil {
		s.beforeLogRootOpen()
	}
	dir, err := os.OpenRoot(root)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil {
		dir.Close()
		return nil, err
	}
	if !os.SameFile(checked, opened) {
		dir.Close()
		return nil, errLogNotOwnerOnly
	}
	return dir, nil
}

// LogScriptRun returns a bounded tail after confirming the record belongs to
// the requested agent. Missing logs are represented by an empty string.
func (s *Supervisor) LogScriptRun(agentName, id string) (string, error) {
	file, _, err := s.openScriptLog(agentName, id)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() > maxLogBytes {
		if _, err := file.Seek(info.Size()-maxLogBytes, io.SeekStart); err != nil {
			return "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(file, maxLogBytes))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// OpenScriptLog opens the whole log of one of the agent's runs for download
// and returns its file name.
func (s *Supervisor) OpenScriptLog(agentName, runID string) (io.ReadCloser, string, error) {
	return s.openScriptLog(agentName, runID)
}

// RemoveScript removes a finished definition, its runs, and their logs and
// state files.
func (s *Supervisor) RemoveScript(agentName, id string) error {
	if err := s.checkRunning(); err != nil {
		return err
	}
	definition, err := s.cfg.Store.GetDefinition(agentName, id)
	if err != nil {
		return err
	}
	if definition.State == StateActive {
		return fmt.Errorf("cannot remove active script %q; cancel it first: %w", id, ErrActive)
	}
	logPaths, err := s.removableScriptLogs(agentName, id)
	if err != nil {
		return err
	}
	moved, err := s.quarantineScriptLogs(logPaths)
	if err != nil {
		return err
	}
	if err := s.cfg.Store.RemoveDefinition(agentName, id); err != nil {
		s.restoreScriptLogs(moved)
		return err
	}
	s.discardScriptLogs(moved, logPaths)
	return nil
}

// removableScriptLogs returns the validated log path of every run of a script,
// or an error when one of the runs is still active.
func (s *Supervisor) removableScriptLogs(agentName, id string) ([]string, error) {
	runs, err := s.cfg.Store.ListRuns(agentName, id)
	if err != nil {
		return nil, err
	}
	logPaths := make([]string, 0, len(runs))
	for _, run := range runs {
		if run.Status == RunPending || run.Status == RunRunning {
			return nil, fmt.Errorf("cannot remove script %q with an active run: %w", id, ErrActive)
		}
		if run.LogPath == "" {
			continue
		}
		_, path, err := scriptLogLocation(agentName, run.LogPath)
		if err != nil {
			return nil, err
		}
		logPaths = append(logPaths, path)
	}
	return logPaths, nil
}

// quarantinedScriptLog is a run log moved aside while its script is removed.
type quarantinedScriptLog struct{ from, to string }

// quarantineScriptLogs moves the existing logs aside so that a failed removal
// can restore them. On an error every log is already back in place.
func (s *Supervisor) quarantineScriptLogs(logPaths []string) ([]quarantinedScriptLog, error) {
	moved := make([]quarantinedScriptLog, 0, len(logPaths))
	for index, path := range logPaths {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			s.restoreScriptLogs(moved)
			return nil, err
		}
		quarantine := fmt.Sprintf("%s.deleting-%d-%d", path, s.cfg.Clock().UnixNano(), index)
		if _, err := os.Lstat(quarantine); err == nil {
			s.restoreScriptLogs(moved)
			return nil, fmt.Errorf("script log quarantine path already exists: %s", quarantine)
		} else if !os.IsNotExist(err) {
			s.restoreScriptLogs(moved)
			return nil, err
		}
		if err := os.Rename(path, quarantine); err != nil {
			s.restoreScriptLogs(moved)
			return nil, err
		}
		moved = append(moved, quarantinedScriptLog{from: path, to: quarantine})
	}
	return moved, nil
}

// restoreScriptLogs undoes quarantineScriptLogs, last move first.
func (s *Supervisor) restoreScriptLogs(moved []quarantinedScriptLog) {
	for i := len(moved) - 1; i >= 0; i-- {
		if err := os.Rename(moved[i].to, moved[i].from); err != nil && !os.IsNotExist(err) {
			s.cfg.Log.Error("restore script log after failed removal", "from", moved[i].to, "to", moved[i].from, "err", err)
		}
	}
}

// discardScriptLogs deletes the quarantined logs and the state files of a
// removed script. A failure is logged: the script is already gone.
func (s *Supervisor) discardScriptLogs(moved []quarantinedScriptLog, logPaths []string) {
	for _, log := range moved {
		if err := os.Remove(log.to); err != nil && !os.IsNotExist(err) {
			s.cfg.Log.Error("remove quarantined script log", "path", log.to, "err", err)
		}
	}
	for _, path := range logPaths {
		if err := os.Remove(scriptproto.StatePath(path)); err != nil && !os.IsNotExist(err) {
			s.cfg.Log.Error("remove script state", "path", scriptproto.StatePath(path), "err", err)
		}
	}
}
