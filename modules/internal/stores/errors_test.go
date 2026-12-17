package stores

import (
	"errors"
	"fmt"
	"testing"
)

func TestClassifyStoreError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrBadRef, 400, "bad_store_ref"},
		{ErrRefNotFound, 400, "store_ref_not_found"},
		{ErrInvalid, 400, "bad_store"},
		{ErrUnsafe, 400, "bad_store"},
		{ErrExists, 409, "store_exists"},
		{ErrNotFound, 404, "store_not_found"},
		{ErrNotGit, 409, "store_not_git"},
		{ErrLockMismatch, 409, "skills_lock_mismatch"},
		{ErrRefresh, 409, "store_refresh_failed"},
		{ErrCatalogBusy, 409, "store_busy"},
		{&ImagefileError{Err: ErrInvalid}, 400, "bad_imagefile"},
		{errors.New("private error"), 0, ""},
	} {
		status, code := ClassifyError(fmt.Errorf("source: %w", tc.err))
		if status != tc.status || code != tc.code {
			t.Errorf("%v classified as %d %q, want %d %q", tc.err, status, code, tc.status, tc.code)
		}
	}
}
