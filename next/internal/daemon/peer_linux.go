package daemon

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// procfs lists TCP addresses as native-endian words, including IPv4-mapped clients.
func procAddr(a netip.AddrPort, v6 bool) string {
	raw := a.Addr().As16()
	b := raw[:]
	if !v6 {
		b = b[12:]
	}
	var out strings.Builder
	for i := 0; i < len(b); i += 4 {
		fmt.Fprintf(&out, "%08X", binary.NativeEndian.Uint32(b[i:]))
	}
	fmt.Fprintf(&out, ":%04X", a.Port())
	return out.String()
}

func peerSocket(client, server netip.AddrPort, v6 bool) string {
	path := "/proc/net/tcp"
	if v6 {
		path += "6"
	} else if !client.Addr().Is4() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	src, dst := procAddr(client, v6), procAddr(server, v6)
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) > 9 && fields[1] == src && fields[2] == dst && fields[3] == "01" && fields[9] != "0" {
			return "socket:[" + fields[9] + "]"
		}
	}
	return ""
}

func ownsConnection(group int, peer, addr string) bool {
	if group <= 1 {
		return false
	}
	client, err := netip.ParseAddrPort(peer)
	if err != nil {
		return false
	}
	server, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false
	}
	target := peerSocket(client, server, false)
	if target == "" {
		target = peerSocket(client, server, true)
	}
	if target == "" {
		return false
	}
	processes, _ := os.ReadDir("/proc")
	for _, entry := range processes {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if pg, err := syscall.Getpgid(pid); err != nil || pg != group {
			continue
		}
		dir := "/proc/" + entry.Name() + "/fd/"
		files, _ := os.ReadDir(dir)
		for _, file := range files {
			if link, _ := os.Readlink(dir + file.Name()); link == target {
				return true
			}
		}
	}
	return false
}
