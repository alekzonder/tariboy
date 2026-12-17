package agentapi

import "testing"

func TestAssessmentRoutesBelongToModule(t *testing.T) {
	t.Parallel()
	for _, route := range [][2]string{{"GET", "/tools/assessment/ls"}, {"GET", "/tools/assessment/show/{id}"}, {"POST", "/tools/assessment/add"}} {
		if CoreRouteTaken(route[0], route[1]) {
			t.Errorf("core still owns %s %s", route[0], route[1])
		}
	}
}
