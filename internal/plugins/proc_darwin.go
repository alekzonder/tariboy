package plugins

import (
	"bytes"
	"fmt"

	"golang.org/x/sys/unix"
)

// readProc reads the identity of pid through sysctl: real uid and parent pid
// from kern.proc.pid, the executable path from kern.procargs2. The working
// directory is not available without cgo and stays empty, so on darwin only
// the executable can prove a process is the plugin's.
func readProc(pid int) (procInfo, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return procInfo{}, err
	}
	if int(kp.Proc.P_pid) != pid {
		return procInfo{}, fmt.Errorf("pid %d: no such process", pid)
	}
	info := procInfo{ruid: int(kp.Eproc.Pcred.P_ruid), ppid: int(kp.Eproc.Ppid)}
	// kern.procargs2: argc (int32), then the exec path, NUL-terminated.
	if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil && len(raw) > 4 {
		path := raw[4:]
		if i := bytes.IndexByte(path, 0); i >= 0 {
			path = path[:i]
		}
		info.exe = string(path)
	}
	return info, nil
}
