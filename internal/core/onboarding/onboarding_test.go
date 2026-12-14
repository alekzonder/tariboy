package onboarding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

func newHost(t *testing.T) *Host {
	t.Helper()
	workdir := t.TempDir()
	db, err := catalogdb.OpenDB(workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "images"), 0700); err != nil {
		t.Fatal(err)
	}
	return &Host{DB: storetest.Open(t), Source: source, Catalog: stores.New(db, workdir, &image.Store{Dir: t.TempDir()})}
}

func marker(t *testing.T, s *Host) string {
	t.Helper()
	v, _, err := s.DB.ConfigGet(ConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRegistrationFailureAndRetry(t *testing.T) {
	t.Parallel()
	s := newHost(t)
	source := s.Source
	s.Source = filepath.Join(source, "missing")
	if _, ok, err := s.RegisterDefault(t.Context()); ok || err == nil || marker(t, s) != StateFailed {
		t.Fatalf("failure = %v, %v, %q", ok, err, marker(t, s))
	}
	s.Source = source
	if _, ok, err := s.RegisterDefault(t.Context()); !ok || err != nil || marker(t, s) != StateRegistered {
		t.Fatalf("retry = %v, %v, %q", ok, err, marker(t, s))
	}
}

func TestMarkRemovedIgnoresOtherStores(t *testing.T) {
	t.Parallel()
	f := newHost(t)
	if err := MarkRemoved(f.DB, storeproto.Registration{Name: "other", Source: "/x"}, f.Source); err != nil {
		t.Fatal(err)
	}
	if got := marker(t, f); got != "" {
		t.Fatalf("key = %q, want absent", got)
	}
	if err := MarkRemoved(f.DB, storeproto.Registration{Name: "fork", Source: f.Source}, f.Source); err != nil {
		t.Fatal(err)
	}
	if got := marker(t, f); got != "removed" {
		t.Fatalf("key = %q, want removed", got)
	}
}

type delayedAdd struct {
	*stores.Catalog
	f    *Host
	name string
	lost bool
}

func (d delayedAdd) Add(ctx context.Context, _, source, ref string) (storeproto.Registration, error) {
	reg, err := d.Catalog.Add(ctx, d.name, source, ref)
	if err != nil {
		return reg, err
	}
	removed, err := d.Catalog.Remove(ctx, reg.Name)
	if err != nil {
		return reg, err
	}
	if err := MarkRemoved(d.f.DB, removed, source); err != nil {
		return reg, err
	}
	if d.lost {
		return storeproto.Registration{}, errors.New("lost acknowledgement")
	}
	return reg, nil
}

func TestOnboardingRemovalBeforeAddReply(t *testing.T) {
	t.Parallel()
	for _, name := range []string{DefaultStoreName, "alias"} {
		for _, lost := range []bool{false, true} {
			s := newHost(t)
			catalog := s.Catalog.(*stores.Catalog)
			s.Catalog = delayedAdd{catalog, s, name, lost}
			if _, ok, err := s.RegisterDefault(t.Context()); ok || (err != nil) != lost || marker(t, s) != StateRemoved {
				t.Fatalf("name=%s lost=%v marker=%q registered=%v err=%v", name, lost, marker(t, s), ok, err)
			}
			s.Catalog = catalog
			if _, ok, err := s.RegisterDefault(t.Context()); ok || err != nil {
				t.Fatalf("restart: registered=%v, err=%v", ok, err)
			}
		}
	}
}
