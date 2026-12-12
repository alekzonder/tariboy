package modproto

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestIsModuleUnavailableServiceError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("module_unavailable"), false},
		{&ServiceError{Status: http.StatusServiceUnavailable, Code: "internal"}, false},
		{&ServiceError{Status: http.StatusInternalServerError, Code: CodeModuleUnavailable}, false},
		{fmt.Errorf("outer: %w", &ServiceError{Status: http.StatusServiceUnavailable, Code: CodeModuleUnavailable}), true},
	} {
		if got := IsModuleUnavailable(tc.err); got != tc.want {
			t.Errorf("IsModuleUnavailable(%v) = %t, want %t", tc.err, got, tc.want)
		}
	}
}
