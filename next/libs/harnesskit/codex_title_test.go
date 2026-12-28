package harnesskit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const generatedTitle = "Открытие внешних ссылок веб-интерфейса в отдельной вкладке"

const titleServer = `exec python3 -c '
import json,sys,os
mode = os.environ["CASE"]
def emit(method, **params):
    print(json.dumps(dict(method=method,params=params)),flush=True)
for line in sys.stdin:
    msg = json.loads(line)
    m,p = msg["method"],msg["params"]
    if m == "initialized": continue
    def reply(**data): print(json.dumps(dict(id=msg["id"],result=data)),flush=True)
    with open("calls","a") as out: print(m,file=out)
    if m=="initialize": reply(userAgent="codex/0.180.0")
    elif m=="config/read": reply(config=dict(mcp_servers=dict(example=dict(command="private"))))
    elif m=="thread/start" and not p.get("ephemeral"):
        reply(model="test",thread=dict(id="main",name=None,modelProvider="tariboy"))
    elif m=="thread/start":
        assert p["config"]["mcp_servers"] == {"example":{"enabled":False}}
        provider = "other" if mode=="provider" else "tariboy"
        reply(model="test",thread=dict(id="aux",ephemeral=True,modelProvider=provider),approvalPolicy="never",sandbox=dict(type="readOnly"))
    elif m=="turn/start" and p["threadId"]=="main": reply(turn=dict(id="active"))
    elif m=="turn/start":
        reply(turn=dict(id="helper"))
        emit("item/agentMessage/delta",threadId="aux",turnId="helper",delta="private")
        title = os.environ["TITLE"] if mode=="ok" else "Name"
        if mode=="oversize": title = "я"*161
        text = "plain text" if mode=="invalid" else json.dumps(dict(title=title))
        emit("item/completed",threadId="aux",turnId="helper",item=dict(type="agentMessage",text=text))
        emit("item/completed",threadId="aux",turnId="other",item=dict(type="agentMessage",text="foreign"))
        emit("turn/completed",threadId="aux",turn=dict(id="helper",status="failed" if mode=="failure" else "completed"))
    elif m=="thread/read":
        if mode=="race": emit("thread/name/updated",threadId="main",threadName="Existing")
        reply(thread=dict(id="main",name="Existing" if mode=="named" else None))
    elif m=="thread/name/set":
        reply()
        emit("thread/name/updated",threadId="main",threadName=p["name"])
    elif m=="turn/interrupt":
        assert p==dict(threadId="main",turnId="active")
        reply()
    elif m=="turn/steer":
        assert p["threadId"]=="main" and p["expectedTurnId"]=="active"
        reply(turnId="active")
    else: reply()
'`

func TestCodexTitleIsolation(t *testing.T) {
	for _, mode := range []string{"ok", "oversize", "invalid", "failure", "race", "named", "provider"} {
		t.Run(mode, func(t *testing.T) {
			c := processFixture(t, "codex", "session", titleServer)
			c.Env = append(c.Env, "CASE="+mode, "TITLE="+generatedTitle)
			c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:1/v1"}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Send("First"); err != nil {
				t.Fatal(err)
			}
			before := s.Snapshot()
			s.GenerateTitle("First")
			s.GenerateTitle("Second")
			// Each round trip lets the child process the previous callback.
			for range 6 {
				if err := s.Steer("active", "more"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Cancel(); err != nil {
				t.Fatal(err)
			}
			calls, _ := os.ReadFile(filepath.Join(c.CWD, "calls"))
			log := string(calls)
			if strings.Count(log, "thread/start") != 2 || strings.Count(log, "thread/unsubscribe") != 1 ||
				strings.Contains(log, "thread/name/set") != (mode == "ok") ||
				(mode == "provider" && strings.Count(log, "turn/start") != 1) {
				t.Fatal(log)
			}
			if got := s.Snapshot(); got.RequestID != "active" || got.TurnID != "active" || got.Seq != before.Seq {
				t.Fatal(got)
			}
			if mode == "ok" || mode == "race" {
				want := map[string]string{"ok": generatedTitle, "race": "Existing"}[mode]
				if title := s.SessionTitle(); title == nil || *title != want {
					t.Fatal(title)
				}
			}
		})
	}
}
