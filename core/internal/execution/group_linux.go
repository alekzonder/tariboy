package execution

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A container's PID 1 may never reap orphaned zombies. They cannot run but
// keep kill(-pgid, 0) successful even after the whole group has exited.
func liveGroup(pid int) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	group := strconv.Itoa(pid)
	zombie := false
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		stat := string(data)
		fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
		if len(fields) < 3 {
			return false, errors.New("invalid process stat")
		}
		if fields[2] != group {
			continue
		}
		if fields[0] != "Z" {
			return true, nil
		}
		zombie = true
	}
	return !zombie, nil
}
