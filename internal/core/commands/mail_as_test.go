package commands

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestMailAsCustomer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ operator, as, want string }{
		{"", "", "user:customer"},
		{"shared", " ", "user:shared"},
		{"shared", " agent:worker ", "agent:worker"},
	} {
		got := mailAs(&dispatch.Ctx{Operator: tc.operator}, registry.Request{Params: registry.Params{"as": tc.as}})
		if got != tc.want {
			t.Errorf("mailAs(%q, %q) = %q, want %q", tc.operator, tc.as, got, tc.want)
		}
	}
}
