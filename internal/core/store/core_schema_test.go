package store

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Check the inputs too. A temporary module table, a data read or a foreign key
// that is removed by a later migration would not show up in the final schema.
func TestCoreWithoutTasksOrStoresSchema(t *testing.T) {
	t.Parallel()
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	const table = `(image_stores|tasks|tasks?_\w+|installation|goal_owners|goal_owner_epoch|pool_member_identities|trigger_delivery)\b`
	private := regexp.MustCompile(`(?i)\b(table|references|from|join|into|update|on|to)\s+(if (not )?exists\s+)?(main\.)?["'\x60\[]?` + table)
	comments := regexp.MustCompile(`--[^\n]*`)
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
		sql, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if match := private.Find(comments.ReplaceAll(sql, nil)); match != nil {
			t.Errorf("%s uses private module SQL: %s", entry.Name(), match)
		}
	}
	path := filepath.Join(t.TempDir(), "core.db")
	for attempt := range 3 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		verifyCoreSchema(t, s, names, attempt)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func verifyCoreSchema(t *testing.T, s *Store, names []string, attempt int) {
	t.Helper()
	if v, err := s.SchemaVersion(); err != nil || v != len(names) {
		t.Errorf("open %d: version = %d, %v, want %d applied names", attempt, v, err, len(names))
	}
	var applied string
	if err := s.Reader().QueryRow(`SELECT group_concat(name, ',' ORDER BY name) FROM schema_migrations`).Scan(&applied); err != nil || applied != strings.Join(names, ",") {
		t.Fatalf("open %d: applied names = %s, %v, want %v", attempt, applied, err, names)
	}
	var tables string
	var addresses, cursors int
	err := s.Reader().QueryRow(`SELECT
		(SELECT coalesce(group_concat(name), '') FROM sqlite_schema WHERE
			tbl_name GLOB 'task_*' OR tbl_name IN ('image_stores','tasks','installation','goal_owners','goal_owner_epoch','pool_member_identities','trigger_delivery')),
		(SELECT count(*) FROM mail_addresses WHERE address LIKE 'queue:%' OR module='tasks'),
		(SELECT count(*) FROM mail_address_cursors WHERE module='tasks')`).Scan(&tables, &addresses, &cursors)
	if err != nil {
		t.Fatal(err)
	}
	if tables != "" || addresses != 0 || cursors != 0 {
		t.Errorf("open %d: core contains private module objects %q, %d addresses and %d cursors", attempt, tables, addresses, cursors)
	}
}
