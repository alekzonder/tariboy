package daemon

import (
	"maps"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestMergeNightlyAssessments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider string
		bundled  bool
		want     string
	}{
		{"assessments", true, "assessments"},
		{"assessments", false, "module:assessments:assessments"},
		{"tasks", true, "module:tasks:assessments"},
		{"other", true, "module:other:assessments"},
	} {
		got := map[string]int64{}
		m := plugins.ModuleInfo{Name: tc.provider, Bundled: tc.bundled}
		resp := modproto.MaintenanceNightlyResponse{Deleted: map[string]int64{"assessments": 2, "extra": 0}}
		want := map[string]int64{tc.want: 2, "module:" + tc.provider + ":extra": 0}
		if err := mergeNightly(got, m, resp); err != nil || !maps.Equal(got, want) {
			t.Errorf("%s bundled=%t: got %v, %v, want %v", tc.provider, tc.bundled, got, err, want)
		}
	}
}
