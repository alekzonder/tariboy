package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/aiproxy"
)

func TestUpgradeWithOldShim(t *testing.T) {
	for _, path := range []string{"sessions/run", "agents/a/iterations/iter"} {
		c := Config{BaseDir: t.TempDir(), Proxy: Proxy{Enabled: true}}
		dir := filepath.Join(c.BaseDir, path)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "shim.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
			t.Fatal(err)
		}
		if c.CheckProxy() == nil {
			t.Fatal("upgrade with an active old shim")
		}
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
			t.Fatal(err)
		}
		if err = c.CheckProxy(); err != nil {
			t.Fatal(err)
		}
		p, err := aiproxy.Open(filepath.Join(c.BaseDir, "aiproxy"), aiproxy.Config{})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
			t.Fatal(err)
		}
		if err = c.CheckProxy(); err != nil {
			t.Fatal(err)
		}
	}
}
