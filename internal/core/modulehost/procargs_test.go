package modulehost

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// procArgsBuffer builds a kern.procargs2 buffer: argc, the exec path, NUL
// padding, the arguments and an environment entry.
func procArgsBuffer(exe string, argv ...string) []byte {
	buf := binary.LittleEndian.AppendUint32(nil, uint32(len(argv)))
	buf = append(buf, exe...)
	buf = append(buf, 0, 0, 0, 0) // NUL terminator and alignment padding
	for _, a := range argv {
		buf = append(buf, a...)
		buf = append(buf, 0)
	}
	return append(buf, "HOME=/Users/x\x00"...)
}

// The identity a procargs2 buffer gives verifies an interpreted module by
// its script argument when the exec path is the interpreter, and never on a
// script outside the module directory or a relative one.
func TestProcArgsIdentity(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "modules", "mod")
	script := filepath.Join(dir, "1.0.0", "module.py")
	native := filepath.Join(dir, "1.0.0", "module")
	outside := filepath.Join(root, "modules", "mod-other", "1.0.0", "module.py")
	for _, f := range []string{script, native, outside} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		raw  []byte
		want bool
	}{
		{"native binary", procArgsBuffer(native, native), true},
		{"shebang script", procArgsBuffer("/usr/bin/python3", "/usr/bin/python3", script), true},
		{"env form", procArgsBuffer("/usr/bin/env", "/usr/bin/env", "python3", script), true},
		{"script outside", procArgsBuffer("/usr/bin/python3", "/usr/bin/python3", outside), false},
		{"relative script", procArgsBuffer("/usr/bin/python3", "/usr/bin/python3", "1.0.0/module.py"), false},
		{"third argument without env", procArgsBuffer("/usr/bin/python3", "/usr/bin/python3", "-u", script), false},
		{"interpreter alone", procArgsBuffer("/usr/bin/python3", "/usr/bin/python3"), false},
	}
	for _, c := range cases {
		info, err := procArgsIdentity(c.raw)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := insideDir(info, dir); got != c.want {
			t.Errorf("%s: insideDir = %v, want %v (info %+v)", c.name, got, c.want, info)
		}
	}
}

// A truncated or malformed buffer is an error, never a panic, and so never
// verifies.
func TestParseProcArgsMalformed(t *testing.T) {
	t.Parallel()
	good := procArgsBuffer("/usr/bin/python3", "/usr/bin/python3", "/p/mod/module.py")
	bad := map[string][]byte{
		"empty":        nil,
		"short argc":   {1, 0},
		"no exec":      binary.LittleEndian.AppendUint32(nil, 1),
		"no exec nul":  append(binary.LittleEndian.AppendUint32(nil, 1), "/usr/bin/python3"...),
		"empty exec":   append(binary.LittleEndian.AppendUint32(nil, 1), 0, 'a', 0),
		"zero argc":    procArgsBuffer("/usr/bin/python3"),
		"negative":     append(binary.LittleEndian.AppendUint32(nil, 0xffffffff), "/x\x00a\x00"...),
		"huge argc":    append(binary.LittleEndian.AppendUint32(nil, 1<<30), "/x\x00a\x00"...),
		"cut argument": good[:len(good)-len("HOME=/Users/x\x00")-3],
	}
	for name, raw := range bad {
		if _, _, err := parseProcArgs(raw); err == nil {
			t.Errorf("%s: parsed without error", name)
		}
		if info, err := procArgsIdentity(raw); err == nil && insideDir(info, "/p/mod") {
			t.Errorf("%s: verified", name)
		}
	}
	// Every prefix of a good buffer parses or fails cleanly.
	for i := range good {
		_, _, _ = parseProcArgs(good[:i])
	}
	if exe, argv, err := parseProcArgs(good); err != nil || exe != "/usr/bin/python3" ||
		strings.Join(argv, " ") != "/usr/bin/python3 /p/mod/module.py" {
		t.Fatalf("good buffer = %q %q %v", exe, argv, err)
	}
}
