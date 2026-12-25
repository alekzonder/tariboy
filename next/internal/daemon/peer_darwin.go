package daemon

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// The bundled lsof can restrict the connected sockets to one process group.
func ownsConnection(group int, peer, addr string) bool {
	if group <= 1 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-g", strconv.Itoa(group), "-iTCP", "-sTCP:ESTABLISHED", "-Fn")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return err == nil && strings.Contains(string(out), "\nn"+peer+"->"+addr+"\n")
}
