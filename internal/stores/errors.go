package stores

import (
	"errors"
	"net/http"
)

// ClassifyError returns the public HTTP status and code for a catalog or
// source error. An empty code means the diagnostic must stay private.
func ClassifyError(err error) (int, string) {
	if _, ok := errors.AsType[*ImagefileError](err); ok {
		return http.StatusBadRequest, "bad_imagefile"
	}
	switch {
	case errors.Is(err, ErrBadRef):
		return http.StatusBadRequest, "bad_store_ref"
	case errors.Is(err, ErrRefNotFound):
		return http.StatusBadRequest, "store_ref_not_found"
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrUnsafe):
		return http.StatusBadRequest, "bad_store"
	case errors.Is(err, ErrExists):
		return http.StatusConflict, "store_exists"
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound, "store_not_found"
	case errors.Is(err, ErrNotGit):
		return http.StatusConflict, "store_not_git"
	case errors.Is(err, ErrLockMismatch):
		return http.StatusConflict, "skills_lock_mismatch"
	case errors.Is(err, ErrRefresh):
		return http.StatusConflict, "store_refresh_failed"
	case errors.Is(err, ErrCatalogBusy):
		return http.StatusConflict, "store_busy"
	default:
		return 0, ""
	}
}
