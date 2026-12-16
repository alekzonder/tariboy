package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/commands"
)

func TestGroupsProvider(t *testing.T) {
	bin, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	base := newModuleBase(t)
	d := startTasksAtReady(t, base, bin, Options{})
	d.createAgent(t, "solo", "context")
	sock := d.p.Socket()
	const path = "/api/groups"
	waitAnswer(t, sock, "GET", path, 200, `"count":0`)
	check := func(method, suffix, body, want string, status int) {
		t.Helper()
		code, res := unixCall(t, sock, method, path+suffix, body)
		if code != status || !strings.Contains(res, want) {
			t.Fatalf("%s %s = %d %s", method, suffix, code, res)
		}
	}
	check("POST", "", `{"name":"crew"}`, `"members":[]`, 200)
	check("POST", "/crew/assign", `{"agent":"solo"}`, `"group":"crew"`, 200)
	check("PATCH", "/crew/lead", `{"lead":"solo"}`, `"lead":"solo"`, 200)
	check("PATCH", "/crew/name", `{"new_name":"team"}`, `"members":["solo"]`, 200)
	moduleAction(t, sock, "groups", "disable")
	check("GET", "/team", "", "module_unavailable", 503)
	moduleAction(t, sock, "groups", "enable")
	body := waitAnswer(t, sock, "GET", path+"/team", 200, `"lead":"solo"`)
	check("DELETE", "/team/members/solo", "", `"group":""`, 200)
	if os.Geteuid() != 0 {
		var reply struct{ Result commands.GroupView }
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			t.Fatal(err)
		}
		dir := reply.Result.SharedDir
		if err := os.WriteFile(filepath.Join(dir, "data"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		check("DELETE", "/team?volumes=true", "", "volume_cleanup_failed", 409)
		check("GET", "/team", "", "not_found", 404)
		pending := filepath.Join(dir, "../../../.removing/team/shared")
		if err := os.Chmod(pending, 0700); err != nil {
			t.Fatal(err)
		}
	}
	check("DELETE", "/team?volumes=true", "", `"volumes":true`, 200)
	check("GET", "/team", "", "not_found", 404)
	d.stop()
	d = startTasksAtReady(t, base, t.TempDir(), Options{})
	waitAnswer(t, d.p.Socket(), "GET", path, 503, "module_unavailable")
	d.stop()
}
