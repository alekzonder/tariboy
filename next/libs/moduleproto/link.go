package moduleproto

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ProgramDir is outside both the daemon base and the release payload.
func ProgramDir(home, owner string) string {
	return filepath.Join(home, ".local/share/tariboy-next/programs", owner)
}

// LinkedProgram recognizes only the original local link and unchanged copy.
func LinkedProgram(home, path string) (owner, target string, err error) {
	target, err = os.Readlink(path)
	if err != nil {
		return "", "", err
	}
	name := filepath.Base(path)
	dir := filepath.Dir(target)
	owner = filepath.Base(dir)
	invalid := fmt.Errorf("unmanaged or modified module link %s", path)
	if !filepath.IsAbs(home) || path != filepath.Join(home, ".local/bin", name) || !ValidName(owner) || dir != ProgramDir(home, owner) {
		return "", "", invalid
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", "", invalid
	}
	hash, err := CopyExecutable(target, io.Discard)
	if err != nil || target != filepath.Join(dir, fmt.Sprintf("%s-%x", name, hash)) {
		return "", "", invalid
	}
	return owner, target, nil
}
