package api

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestArchiveRoutesBelongToModules(t *testing.T) {
	t.Parallel()
	s := NewServer(registry.New(), &registry.Ctx{})
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/images/{ref}/export"},
		{"POST", "/api/image-imports"},
		{"POST", "/api/image-imports/{id}/apply"},
		{"GET", "/api/groups/{name}/export"},
		{"POST", "/api/team-imports"},
	} {
		if s.RouteTaken(route.method, route.path) {
			t.Errorf("core reserved %s %s", route.method, route.path)
		}
	}
}
