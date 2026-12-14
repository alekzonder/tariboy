package stores

import (
	"context"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func TestRegistrationsReadOnlyNamesAndSources(t *testing.T) {
	t.Parallel()
	db := storetest.Open(t)
	catalog := New(db.DB, t.TempDir(), nil)
	want := Store{Name: "team", Source: "https://example.org/team.git"}
	if _, err := db.DB.ExecContext(t.Context(), `INSERT INTO image_stores(name,source,ref) VALUES(?,?,'release')`, want.Name, want.Source); err != nil {
		t.Fatal(err)
	}
	got, err := catalog.Registrations(t.Context())
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("Registrations = %#v, %v, want only %#v", got, err, want)
	}
}

func TestRegistrationsReadErrors(t *testing.T) {
	t.Parallel()
	catalog := New(nil, t.TempDir(), nil)
	if _, err := catalog.Registrations(t.Context()); !errors.Is(err, errDatabaseUnavailable) {
		t.Fatalf("Registrations without a database = %v", err)
	}

	catalog = New(storetest.Open(t).DB, t.TempDir(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := catalog.Registrations(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Registrations after cancellation = %v", err)
	}
}
