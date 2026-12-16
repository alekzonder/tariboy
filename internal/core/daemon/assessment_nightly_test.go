package daemon

import (
	"maps"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestMergeNightlyAssessments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider      string
		bundled       bool
		want, wantErr string
	}{
		{"assessments", true, "assessments", "module assessments: partial"},
		{"assessments", false, "module:assessments:assessments", "module assessments: partial"},
		{"tasks", true, "module:tasks:assessments", "partial"},
		{"tasks", false, "module:tasks:assessments", "module tasks: partial"},
		{"other", true, "module:other:assessments", "module other: partial"},
	} {
		got := map[string]int64{}
		m := modulehost.ModuleInfo{Name: tc.provider, Bundled: tc.bundled}
		resp := modproto.MaintenanceNightlyResponse{Deleted: map[string]int64{"assessments": 2, "extra": 0}}
		want := map[string]int64{tc.want: 2, "module:" + tc.provider + ":extra": 0}
		if err := mergeNightly(got, m, resp); err != nil || !maps.Equal(got, want) {
			t.Errorf("%s bundled=%t: got %v, %v, want %v", tc.provider, tc.bundled, got, err, want)
		}
		clear(got)
		resp.Error = "partial"
		if err := mergeNightly(got, m, resp); err == nil || err.Error() != tc.wantErr || !maps.Equal(got, want) {
			t.Errorf("%s bundled=%t: got %v, %v, want %v, %s", tc.provider, tc.bundled, got, err, want, tc.wantErr)
		}
	}
}
