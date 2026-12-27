package harnesskit

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const skillServer = `exec python3 -c '
import json, os, sys
mode = os.environ["CASE"]
root = os.environ.get("TARIBOY_SKILLS_DIR")
for line in sys.stdin:
    msg = json.loads(line)
    method, p = msg["method"], msg["params"]
    result, error = {}, None
    if method == "initialized": continue
    if method == "initialize":
        result = dict(userAgent="codex/0.179.0")
    elif method == "skills/extraRoots/set":
        if p["extraRoots"] == []:
            method = "reset"
            if mode == "reset-failed": error = -32603
        else:
            assert p["extraRoots"] == [root]
            if mode == "legacy": error = -32601
            if mode == "unknown-request": error = -32600
            if mode == "internal-error": error = -32603
    elif method == "skills/list":
        assert len(p["cwds"]) == 1 and os.path.samefile(p["cwds"][0], ".") and p["forceReload"] is True
        if mode == "disconnect": sys.exit()
        if mode == "list-error": error = -32603
        skills = [dict(name=n,path=root+"/"+n+"/SKILL.md",enabled=True) for n in ("release","code-review")]
        if mode == "wrong-path": skills[0]["path"] = "/other/release/SKILL.md"
        if mode == "disabled": skills[1]["enabled"] = False
        if mode in ("partial","reset-failed"): skills.pop()
        result = dict(data=[dict(cwd=os.getcwd(),skills=skills,errors=[])])
    elif method.startswith("thread/"):
        result = dict(thread=dict(id="native"))
    elif method.startswith("turn/"):
        open(method.split("/")[1],"w").write(p["input"][0]["text"])
        result = dict(turn=dict(id="turn"),turnId="turn")
    with open("calls","a") as f: print(method,file=f)
    reply = dict(error=dict(code=error,message="rejected")) if error else dict(result=result)
    print(json.dumps(dict(id=msg["id"],**reply)),flush=True)
'`

func TestCodexSessionSkills(t *testing.T) {
	const set = "skills/extraRoots/set\n"
	const native = set + "skills/list\n"
	const reset = native + "reset\n"
	for _, tc := range []struct {
		mode, thread, calls string
		catalog             bool
		fail                error
	}{
		{"native", "start", native, false, nil},
		{"native", "resume", native, false, nil},
		{"native", "fork", native, false, nil},
		{"legacy", "start", set, true, nil},
		{"unknown-request", "start", set, true, nil},
		{"internal-error", "start", set + "reset\n", true, nil},
		{"legacy", "resume", set, false, nil},
		{"legacy", "fork", set, false, nil},
		{"wrong-path", "start", reset, true, nil},
		{"disabled", "start", reset, true, nil},
		{"partial", "start", reset, true, nil},
		{"list-error", "start", reset, true, nil},
		{"reset-failed", "start", reset, false, ErrRejected},
		{"disconnect", "start", set, false, ErrClosed},
		{"empty", "start", "", false, nil},
	} {
		t.Run(tc.mode+"/"+tc.thread, func(t *testing.T) {
			c := processFixture(t, "codex", "session", skillServer)
			c.Iteration = true // Image skills run in agent iterations.
			c.Env = append(c.Env, "CASE="+tc.mode)
			if tc.thread == "resume" {
				c.SessionID = "native"
			}
			if tc.thread == "fork" {
				c.ForkSessionID = "original"
			}
			req := skillBridgeRequest("codex")
			if tc.mode == "empty" {
				req = SkillBridgeRequest{}
			}
			prompt, err := c.PrepareImage(t.Context(), c.CWD, "hello", tc.thread == "start", req)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Open(t.Context(), c)
			if err == nil {
				defer s.Close()
			}
			if !errors.Is(err, tc.fail) {
				t.Fatalf("open: %v, want %v", err, tc.fail)
			}
			check := func(file, want string) {
				t.Helper()
				got, err := os.ReadFile(filepath.Join(c.CWD, file))
				if err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v, want %q", file, got, err, want)
				}
			}
			calls := "initialize\n" + tc.calls
			if err != nil {
				check("calls", calls)
				return
			}
			if err = s.Send(prompt); err != nil {
				t.Fatal(err)
			}
			if err = s.Steer("turn", "more"); err != nil {
				t.Fatal(err)
			}
			check("calls", calls+"thread/"+tc.thread+"\nturn/start\nturn/steer\n")
			want := "hello"
			if tc.catalog {
				want = SkillCatalog(req) + want
			}
			check("start", want)
			check("steer", "more")
		})
	}
}

func TestCodexSkillsOnlyImage(t *testing.T) {
	c := Config{Harness: "codex", Mode: "session"}
	prompt, err := c.PrepareImage(t.Context(), t.TempDir(), "", true, skillBridgeRequest("codex"))
	if err != nil || prompt == "" || c.Skills.PromptPrefix != "" {
		t.Fatalf("skill-only first turn must retain its sole input, got %q, %v", prompt, err)
	}
}
