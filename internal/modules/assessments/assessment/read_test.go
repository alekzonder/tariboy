package assessment

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestReadDuringRetention(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"Get", "List"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			db := openDB(t, dir)
			images := imagesFunc(func(context.Context, modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
				return modproto.IterationImagesResponse{Rows: []modproto.IterationImage{{ID: "it-dev", Agent: "dev"}}}, nil
			})
			svc := New(db, images, nil, nil)
			added, err := svc.Add(t.Context(), "judge", "it-judge", validInput())
			if err != nil {
				t.Fatal(err)
			}
			a := added.Assessment
			// Rollback journaling lets an exclusive lock stall the first SELECT
			// while it holds the module's single connection. Queue the nightly
			// DELETE next, so it runs as soon as the read releases that connection.
			if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
				t.Fatal(err)
			}
			lock, err := sql.Open("sqlite", filepath.Join(dir, DatabaseName))
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if _, err := lock.Exec("BEGIN EXCLUSIVE"); err != nil {
				t.Fatal(err)
			}

			read := make(chan error, 1)
			go func() {
				if method == "Get" {
					got, err := svc.Get(a.ID)
					if err == nil && !reflect.DeepEqual(got, added) {
						err = fmt.Errorf("partial assessment = %+v", got)
					}
					read <- err
					return
				}
				got, err := svc.List(AssessmentFilter{})
				want := AssessmentList{Assessments: []AssessmentSummary{{AssessmentRecord: a.AssessmentRecord, ViolationCount: len(a.Violations)}}}
				if err == nil && !reflect.DeepEqual(got, want) {
					err = fmt.Errorf("partial list = %+v", got)
				}
				read <- err
			}()
			if !testutil.WaitFor(time.Second, func() bool { return db.Stats().InUse == 1 }) {
				t.Fatal("read did not acquire the connection")
			}
			deleted := make(chan error, 1)
			go func() {
				_, err := db.Exec("DELETE FROM assessments WHERE created_at <= ?", a.CreatedAt)
				deleted <- err
			}()
			if !testutil.WaitFor(time.Second, func() bool { return db.Stats().WaitCount > 0 }) {
				t.Fatal("retention did not queue behind the read")
			}
			if _, err := lock.Exec("ROLLBACK"); err != nil {
				t.Fatal(err)
			}
			if err := <-read; err != nil {
				t.Error(err)
			}
			if err := <-deleted; err != nil {
				t.Error(err)
			}
			wantNoAssessmentRows(t, db)
		})
	}
}
