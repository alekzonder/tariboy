package assessment

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func openDB(t testing.TB, workdir string) *sql.DB {
	t.Helper()
	db, err := OpenDB(workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPrivateAssessmentDB(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := openDB(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "assessments.db")); err != nil {
		t.Fatal(err)
	}
	if db.Stats().MaxOpenConnections != 1 {
		t.Fatal("expected a single connection")
	}
	var tables string
	if err := db.QueryRow(`SELECT group_concat(name, ',' ORDER BY name) FROM sqlite_schema WHERE type='table'`).Scan(&tables); err != nil ||
		tables != "assessment_axes,assessment_violations,assessments,schema_migrations,sqlite_sequence" {
		t.Fatalf("tables = %s, %v", tables, err)
	}
	var indexes string
	if err := db.QueryRow(`SELECT group_concat(name, ',' ORDER BY name) FROM sqlite_schema WHERE type='index' AND sql IS NOT NULL`).Scan(&indexes); err != nil ||
		indexes != "idx_assessment_violations_assessment,idx_assessments_assessor,idx_assessments_created,idx_assessments_image,idx_assessments_iteration_created,idx_assessments_subject,idx_assessments_task_iteration_created" {
		t.Fatalf("indexes = %s, %v", indexes, err)
	}
	for name, want := range map[string]string{
		"idx_assessments_iteration_created":      "iteration_id,created_at",
		"idx_assessments_task_iteration_created": "task_key,iteration_id,created_at",
	} {
		var got string
		if err := db.QueryRow(`SELECT group_concat(name, ',' ORDER BY seqno) FROM pragma_index_info(?)`, name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("index %s has columns %q, want %q", name, got, want)
		}
	}
	svc := New(db, imagesFunc(func(context.Context, modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
		return modproto.IterationImagesResponse{Rows: []modproto.IterationImage{{ID: "it-dev", Agent: "dev"}}}, nil
	}), nil, nil)
	wantNoAssessmentRows(t, db)
	added, err := svc.Add(t.Context(), "judge", "it-judge", validInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openDB(t, dir)
	got, err := New(db, nil, nil, nil).Get(added.Assessment.ID)
	if err != nil || !reflect.DeepEqual(got, added) {
		t.Fatalf("reopened assessment = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		query string
		code  int
	}{
		{`UPDATE assessment_axes SET axis = 'other' WHERE axis = 'role'`, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{`UPDATE assessment_axes SET axis = 'image_process' WHERE axis = 'task_fit'`, sqlite3.SQLITE_CONSTRAINT_UNIQUE},
		{`UPDATE assessment_violations SET evidence_kind = 'mail'`, sqlite3.SQLITE_CONSTRAINT_CHECK},
	} {
		_, err := db.Exec(tc.query)
		var se *sqlite.Error
		if !errors.As(err, &se) || se.Code() != tc.code {
			t.Errorf("%s: got %v, want SQLite constraint code %d", tc.query, err, tc.code)
		}
	}
	if _, err := db.Exec("DELETE FROM assessments"); err != nil {
		t.Fatal(err)
	}
	wantNoAssessmentRows(t, db)
}

type imagesFunc func(context.Context, modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error)

func (fn imagesFunc) IterationImages(ctx context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
	return fn(ctx, req)
}

// Read the real projection from a separate core database.
func coreImages(t testing.TB, db, core *sql.DB) Images {
	t.Helper()
	return imagesFunc(func(ctx context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
		if db.Stats().InUse != 0 {
			t.Fatal("assessment DB in use during image lookup")
		}
		tx, err := core.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return store.IterationImages(ctx, tx, req)
	})
}

func TestImageLookupIDsAndFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tc := range []struct {
		subject string
		ids     []string
	}{
		{"it-dev", []string{"it-judge", "it-dev"}},
		{"it-judge", []string{"it-judge"}},
		{"", []string{"it-judge"}},
	} {
		in := validInput()
		in.IterationID, in.TaskKey = tc.subject, f.task
		failure := errors.New("image lookup failed")
		f.svc.images = imagesFunc(func(ctx context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
			if ctx != t.Context() || !slices.Equal(req.IDs, tc.ids) || f.db.Stats().InUse != 0 {
				t.Fatalf("image lookup = %+v, want %v on caller context and idle store", req, tc.ids)
			}
			return modproto.IterationImagesResponse{}, failure
		})
		if _, err := f.svc.Add(t.Context(), "judge", "it-judge", in); !errors.Is(err, failure) {
			t.Fatalf("Add error = %v", err)
		}
		wantNoAssessmentRows(t, f.db)
	}
}
