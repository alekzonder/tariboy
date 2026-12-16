package modulehost

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// readProc reads the identity of pid from /proc: real uid and parent pid
// from status, the executable and the working directory from their links.
func readProc(pid int) (procInfo, error) {
	dir := "/proc/" + strconv.Itoa(pid)
	f, err := os.Open(dir + "/status")
	if err != nil {
		return procInfo{}, err
	}
	defer f.Close()
	info := procInfo{ruid: -1, ppid: -1}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(val)
		if len(fields) == 0 {
			continue
		}
		switch key {
		case "Uid":
			info.ruid, _ = strconv.Atoi(fields[0])
		case "PPid":
			info.ppid, _ = strconv.Atoi(fields[0])
		}
	}
	if err := sc.Err(); err != nil {
		return procInfo{}, err
	}
	if info.ruid < 0 || info.ppid < 0 {
		return procInfo{}, fmt.Errorf("pid %d: no Uid or PPid in status", pid)
	}
	// An unreadable link leaves the field empty: it then matches nothing.
	if exe, err := os.Readlink(dir + "/exe"); err == nil {
		info.exe = strings.TrimSuffix(exe, " (deleted)")
	}
	if cwd, err := os.Readlink(dir + "/cwd"); err == nil {
		info.cwd = strings.TrimSuffix(cwd, " (deleted)")
	}
	return info, nil
}
