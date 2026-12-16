package modkit

import (
	"context"
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
)

func TestRunPrivateSocketDirGivesSocketMode0600(t *testing.T) {
	t.Parallel()
	// startRun puts the socket in a testutil.ShortDir directory, which is 0700.
	r, _ := startRun(t, t.TempDir(), nil)
	if fi, err := os.Stat(r.cfg.Socket); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v, %v", fi, err)
	}
	if err := modulehost.NewClient(r.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.cancel()
	<-r.done
}
