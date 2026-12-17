package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/store"
)

func schedulerBin(t *testing.T) string {
	t.Helper()
	bins, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	const name = "tariboy-module-scheduler"
	if err := os.Link(filepath.Join(bins, name), filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestSchedulerProvider(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	bin, base := schedulerBin(t), newModuleBase(t)
	// Health alone must not admit writes before startup reconciliation.
	reconciling, release := make(chan struct{}), make(chan struct{})
	signal := sync.OnceFunc(func() { close(reconciling) })
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	d := startTasksAtReady(t, base, bin, Options{Spawner: &captureSpawner{fired: make(chan struct{})}, wrapCoreAPI: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/scheduler/disabled-periods") {
				signal()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}})
	d.createAgent(t, "solo", "context,schedule")
	sock := d.p.Socket()
	const list = "/api/agents/solo/schedules"
	const rule = "/api/agents/solo/loop/schedule"
	select {
	case <-reconciling:
	case <-time.After(5 * time.Second):
		t.Fatal("Scheduler did not call the private API")
	}
	if code, body := unixCall(t, sock, "POST", rule, `{"value":"FREQ=DAILY"}`); code != 503 || !strings.Contains(body, "module_unavailable") {
		t.Fatal(code, body)
	}
	unblock()
	waitAnswer(t, sock, "GET", list, 200, `"count":0`)
	workflowRequest(t, sock, "POST", "/api/agents/solo/start", "")
	tools := toolsSocket(d.p, "solo")
	waitAnswer(t, tools, "GET", "/tools/schedule/ls", 200, `"ok":true`)
	if code, body := unixCall(t, sock, "POST", rule, `{"value":"FREQ=SECONDLY"}`); code != 400 || !strings.Contains(body, "bad_schedule") {
		t.Fatal(code, body)
	}
	checkCombinedSchedules(t, d, tools)
	spec := time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339)
	workflowRequest(t, tools, "POST", "/tools/schedule/add", fmt.Sprintf(`{"kind":"oneshot","spec":%q,"message":{"subject":"scheduled","text":"ping","kind":"reminder"}}`, spec))
	workflowRequest(t, sock, "POST", "/api/agents/solo/stop", "")
	waitLetter(t, d.p, "agent:solo", "system:schedule", "reminder")
	// Core mail commits before the provider acknowledges the firing.
	waitAnswer(t, sock, "GET", list, 200, `"enabled":false`)
	workflowRequest(t, sock, "POST", rule, `{"value":"RRULE:FREQ=DAILY;BYHOUR=9;BYMINUTE=30"}`)
	waitAnswer(t, sock, "GET", "/api/agents", 200, "RRULE:FREQ=DAILY")
	waitAnswer(t, sock, "GET", "/api/agents/solo", 200, "schedule_next_at")
	d.stop()
	d = startTasksAtReady(t, base, bin, Options{Modules: "off"})
	waitAnswer(t, d.p.Socket(), "GET", list, 503, "module_unavailable")
	d.stop()
	d = startTasksAtReady(t, base, t.TempDir(), Options{})
	waitAnswer(t, d.p.Socket(), "GET", list, 503, "module_unavailable")
	waitAnswer(t, d.p.Socket(), "GET", "/api/agents/solo", 200, `"schedule_unavailable":true`)
	d.stop()
	d = startTasksAtReady(t, base, bin, Options{})
	sock = d.p.Socket()
	waitAnswer(t, sock, "POST", rule, 200, "RRULE:FREQ=DAILY")
	moduleAction(t, sock, "scheduler", "disable")
	waitAnswer(t, sock, "GET", list, 503, "module_unavailable")
	moduleAction(t, sock, "scheduler", "enable")
	waitAnswer(t, sock, "GET", list+"/pending", 200, `"items":[]`)
	waitAnswer(t, sock, "GET", list, 200, `"enabled":false`)
	d.stop()
	st, err := store.Open(d.p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.DB.QueryRow("SELECT count(*) FROM mail WHERE sender='system:schedule' AND kind='reminder'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func checkCombinedSchedules(t *testing.T, d *moduleDaemon, tools string) {
	for range 3 {
		if checkSchedulePair(t, d.p.Socket(), tools) {
			return
		}
	}
	t.Fatal("no concurrent pair allocated in the same second")
}

func checkSchedulePair(t *testing.T, sock, tools string) bool {
	const list = "/api/agents/solo/schedules"
	// Give both databases the same second to allocate their first ID.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	var wg sync.WaitGroup
	var mailStatus int
	var mailBody string
	wg.Go(func() {
		mailStatus, mailBody = unixCall(t, sock, "POST", "/api/mail", `{"as":"agent:solo","to":"user:customer","subject":"question","text":"answer soon","deadline":"1h"}`)
	})
	workflowRequest(t, tools, "POST", "/tools/schedule/add", `{"kind":"cron","spec":"0 9 * * *","message":{"text":"ping"}}`)
	wg.Wait()
	if mailStatus != 200 {
		t.Fatal(mailStatus, mailBody)
	}
	var reply struct{ Result commands.AgentScheduleList }
	raw := workflowRequest(t, sock, "GET", list, "")
	if err := json.Unmarshal([]byte(raw), &reply); err != nil || len(reply.Result.Schedules) != 2 {
		t.Fatal(raw, err)
	}
	a, b := reply.Result.Schedules[0], reply.Result.Schedules[1]
	if a.Kind == "cron" {
		a, b = b, a
	}
	deadline, ok := strings.CutSuffix(a.ID, "-000000001")
	prefix, valid := strings.CutSuffix(b.ID, "-m000000001")
	if !ok || !valid || a.Kind != "oneshot" || b.Kind != "cron" {
		t.Fatal(raw)
	}
	for _, row := range []commands.AgentSchedule{b, a} {
		if !strings.Contains(workflowRequest(t, tools, "GET", "/tools/schedule/ls", ""), row.ID) {
			t.Fatal(row)
		}
		workflowRequest(t, tools, "POST", "/tools/schedule/cancel", fmt.Sprintf(`{"id":%q}`, row.ID))
		if strings.Contains(workflowRequest(t, sock, "GET", list, ""), row.ID) {
			t.Fatal(row)
		}
	}
	return deadline == prefix
}
