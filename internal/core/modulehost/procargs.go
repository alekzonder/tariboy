package modulehost

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
)

// errProcArgs means a kern.procargs2 buffer is truncated or malformed.
var errProcArgs = errors.New("malformed process arguments")

// parseProcArgs parses a darwin kern.procargs2 buffer: argc as a
// little-endian int32, the exec path NUL-terminated, NUL padding, then argc
// NUL-terminated arguments (the environment follows and is ignored).
func parseProcArgs(raw []byte) (exe string, argv []string, err error) {
	if len(raw) < 4 {
		return "", nil, errProcArgs
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	rest := raw[4:]
	i := bytes.IndexByte(rest, 0)
	if i <= 0 || argc < 1 || argc > len(rest) {
		return "", nil, errProcArgs
	}
	exe, rest = string(rest[:i]), rest[i:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	for range argc {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return "", nil, errProcArgs
		}
		argv = append(argv, string(rest[:j]))
		rest = rest[j+1:]
	}
	return exe, argv, nil
}

// scriptCandidates returns the arguments that name the script of an
// interpreted module: argv[1] (a shebang exec runs "<interp> <script>"), and
// argv[2] when argv[0] is env ("/usr/bin/env <interp> <script>").
func scriptCandidates(argv []string) []string {
	var out []string
	if len(argv) > 1 {
		out = append(out, argv[1])
	}
	if len(argv) > 2 && filepath.Base(argv[0]) == "env" {
		out = append(out, argv[2])
	}
	return out
}

// procArgsIdentity is the identity a kern.procargs2 buffer gives: the exec
// path and the script candidates.
func procArgsIdentity(raw []byte) (procInfo, error) {
	exe, argv, err := parseProcArgs(raw)
	if err != nil {
		return procInfo{}, err
	}
	return procInfo{exe: exe, scripts: scriptCandidates(argv)}, nil
}
