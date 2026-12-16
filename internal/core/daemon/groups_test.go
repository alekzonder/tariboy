package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/protocol"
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

func TestGroupsRunningAgent(t *testing.T) {
	bin, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	base, cwd := newModuleBase(t), t.TempDir()
	stub := filepath.Join(cwd, "run")
	if err := os.WriteFile(stub, []byte(`#!/bin/sh
echo "${TARIBOY_GROUP-unset}|${TARIBOY_GROUP_SHARED_DIR-unset}" >> seen
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_STUB_HARNESS", stub)
	t.Setenv("TARIBOY_SHIM_BIN", filepath.Join(scriptsModuleBinaries(t), "tariboy-shim"))
	t.Setenv("TARIBOY_GROUP", "base")
	if err := os.WriteFile(filepath.Join(base, "global-agent-shell.sh"), []byte("export TARIBOY_GROUP_SHARED_DIR=bad\n"), 0600); err != nil {
		t.Fatal(err)
	}
	prepared := make(chan string, 10)
	d := startTasksAtReady(t, base, bin, workerOptions(t, base, Options{beforePrepare: func(req protocol.IterationPrepareRequest) { prepared <- req.AgentConfig.Group }}))
	defer d.stop()
	sock := d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/groups", 200, `"count":0`)
	spec := fmt.Sprintf(`{"name":"worker","image":"basic:latest","harness":"stub","interactive":false,"group":"crew","cwd":%q,"interval_s":0}`, cwd)
	workflowRequest(t, sock, "POST", "/api/agents", spec)
	const path = "/api/agents/worker"
	workflowRequest(t, sock, "POST", path+"/start", "")
	var result struct{ Result commands.GroupView }
	if err := json.Unmarshal([]byte(workflowRequest(t, sock, "GET", "/api/groups/crew", "")), &result); err != nil {
		t.Fatal(err)
	}
	var seen string
	check := func(group string) {
		t.Helper()
		workflowRequest(t, sock, "POST", path+"/exec", "{}")
		want := "unset|unset\n"
		if group != "" {
			want = group + "|" + result.Result.SharedDir + "\n"
		}
		seen += want
		if !testutil.WaitFor(10*time.Second, func() bool { b, _ := os.ReadFile(filepath.Join(cwd, "seen")); return len(b) > len(seen)-len(want) }) {
			t.Fatal("harness did not run")
		}
		if b, _ := os.ReadFile(filepath.Join(cwd, "seen")); string(b) != seen {
			t.Fatalf("seen %q want %q", b, seen)
		}
		select {
		case got := <-prepared:
			if got != group {
				t.Fatalf("prepare group %q want %q", got, group)
			}
		default:
			t.Fatal("missing prepare")
		}
		waitAnswer(t, sock, "GET", path, 200, `"state":"idle"`)
	}
	check("crew")
	moduleAction(t, sock, "groups", "disable")
	check("")
	if code, body := unixCall(t, sock, "POST", "/api/agents", strings.Replace(spec, "worker", "blocked", 1)); code != 503 || !strings.Contains(body, "module_unavailable") {
		t.Fatal(code, body)
	}
	moduleAction(t, sock, "groups", "enable")
	waitAnswer(t, sock, "GET", "/api/groups/crew", 200, `"members":["worker"]`)
	check("crew")
	moduleAction(t, sock, "groups", "disable")
	workflowRequest(t, sock, "POST", path+"/stop", "")
	workflowRequest(t, sock, "DELETE", path, "")
	d.createAgent(t, "worker", "context")
	moduleAction(t, sock, "groups", "enable")
	waitAnswer(t, sock, "GET", "/api/groups/crew", 200, `"members":[]`)
}

func TestGroupsMail(t *testing.T) {
	bin, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	d := startTasksAtReady(t, newModuleBase(t), bin, Options{})
	defer d.stop()
	sock := d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/groups", 200, `"count":0`)
	for _, name := range []string{"lead", "worker"} {
		d.createAgent(t, name, "context")
	}
	send := func(to string, instant bool, status int, want string) {
		t.Helper()
		body := fmt.Sprintf(`{"as":"agent:lead","to":%q,"text":"standup","instant":%t}`, to, instant)
		code, res := unixCall(t, sock, "POST", "/api/mail", body)
		if code != status || !strings.Contains(res, want) {
			t.Fatalf("%s = %d %s", body, code, res)
		}
	}
	workflowRequest(t, sock, "POST", "/api/groups", `{"name":"crew","lead":"lead"}`)
	send("group:crew", false, 400, "empty_group")
	workflowRequest(t, sock, "POST", "/api/groups/crew/assign", `{"agent":"worker"}`)
	send("agent:worker", true, 403, "instant_not_allowed")
	workflowRequest(t, sock, "POST", "/api/groups/crew/assign", `{"agent":"lead"}`)
	send("group:crew", true, 200, `"to":"agent:worker"`)
	moduleAction(t, sock, "groups", "disable")
	send("group:crew", false, 503, "module_unavailable")
	send("agent:worker", true, 503, "module_unavailable")
	send("agent:worker", false, 200, `"to":"agent:worker"`)
	workflowRequest(t, sock, "POST", "/api/agents/worker/messages/instant-senders", `{"senders":["agent:lead"]}`)
	send("agent:worker", true, 200, `"instant":true`)
	moduleAction(t, sock, "groups", "enable")
	waitAnswer(t, sock, "GET", "/api/groups/crew", 200, `"lead":"lead"`)
	send("group:crew", false, 200, `"to":"agent:worker"`)
	moduleAction(t, sock, "groups", "disable")
	workflowRequest(t, sock, "DELETE", "/api/agents/worker", "")
	d.createAgent(t, "worker", "context")
	moduleAction(t, sock, "groups", "enable")
	waitAnswer(t, sock, "GET", "/api/groups/crew", 200, `"members":["lead"]`)
	send("group:crew", false, 400, "empty_group")
	send("agent:worker", true, 403, "instant_not_allowed")
}
