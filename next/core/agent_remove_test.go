package core

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveRefusesSymlinkedAgentRoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	base := t.TempDir()
	r, err := Open(Options{BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{"PATH=/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cfg := mailAgent(t, r, nil)
	external := t.TempDir()
	work := filepath.Join(external, cfg.Name)
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "agents")
	if err := os.Symlink(external, root); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, cfg.Name); err == nil {
		t.Fatal("accepted symlink as agent root")
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatal("external directory affected", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, cfg.Name); err != nil {
		t.Fatal("retry cleanup", err)
	}
	if err := r.Agents.Remove(ctx, cfg.Name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cleanup marker retained", err)
	}
}
