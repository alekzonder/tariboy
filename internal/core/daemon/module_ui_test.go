package daemon

import (
	"strings"
	"testing"
)

func TestModuleUIRoutes(t *testing.T) {
	d := startTasksAtReady(t, newModuleBase(t), t.TempDir(), Options{})
	defer d.stop()
	waitAnswer(t, d.p.Socket(), "GET", "/api/module-ui", 200, `"result":[]`)
	for body, code := range map[string]string{
		`{"module":"demo","screen":"info","action":"show","revision":"v1"}`:               "module_unavailable",
		`{"module":"demo","screen":"info","action":"show","revision":"v1","url":"other"}`: "invalid_param",
	} {
		if status, raw := unixCall(t, d.p.Socket(), "POST", "/api/module-ui/actions", body); status < 400 || !strings.Contains(raw, code) {
			t.Fatalf("%d %s", status, raw)
		}
	}
}
