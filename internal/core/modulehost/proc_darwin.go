package modulehost

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// readProc reads the identity of pid through sysctl: real uid and parent pid
// from kern.proc.pid, the executable path and the script candidates from
// kern.procargs2. The working directory is not available without cgo and
// stays empty, so on darwin the executable or, for an interpreted module
// whose exec path is the interpreter, the script argument proves a process
// is the module's.
func readProc(pid int) (procInfo, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return procInfo{}, err
	}
	if int(kp.Proc.P_pid) != pid {
		return procInfo{}, fmt.Errorf("pid %d: no such process", pid)
	}
	info := procInfo{ruid: int(kp.Eproc.Pcred.P_ruid), ppid: int(kp.Eproc.Ppid)}
	// An unreadable or malformed buffer leaves exe and scripts empty: the
	// process then matches nothing.
	if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
		if args, err := procArgsIdentity(raw); err == nil {
			info.exe, info.scripts = args.exe, args.scripts
		}
	}
	return info, nil
}
