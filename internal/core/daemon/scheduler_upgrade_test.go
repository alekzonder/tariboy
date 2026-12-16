package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/migrate"
)

func seedBeforeScheduler(t *testing.T, path string, due time.Time) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	files := fstest.MapFS{}
	dir := filepath.Join(tasksBuildDir, "../store/migrations")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= "0096" {
			break
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: data}
	}
	// No timestamps to convert before the first insert.
	if err := migrate.Run(db, files, ".", map[string]migrate.Step{"canonical_timestamps": func(*sql.Tx) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	local := due.In(time.FixedZone("MSK", 3*3600))
	rule := "DTSTART:" + due.Format("20060102T150405Z") + "\nRRULE:FREQ=DAILY;COUNT=1;BYSECOND=0"
	if _, err := db.Exec("INSERT INTO agents(name,image_ref,schedule_rrule) VALUES ('solo','img',?)", rule); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO mail(id,sender,recipient,body,deadline,created_at)
 VALUES ('request','agent:solo','user:customer','question',?,?)`, store.FormatTime(due), store.FormatTime(due.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO schedules(id,agent,kind,spec,recipient,message_template,next_fire_at,enabled,correlation_id) VALUES
 ('held','solo','oneshot',?1,'agent:solo','{"text":"held","kind":"held"}',?1,1,NULL),
 ('quiet','solo','oneshot',?1,'agent:solo','{"text":"quiet"}',?1,0,NULL),
 ('repeat','solo','cron',?2,'agent:solo','{"text":"repeat","kind":"repeat"}',?1,1,NULL),
 ('notice','solo','oneshot',?1,'agent:solo','{"text":"due"}',?1,1,'request')`, store.FormatTime(due), fmt.Sprintf("%d %d * * *", local.Minute(), local.Hour()))
	if err != nil {
		t.Fatal(err)
	}
}

func schedulerCheck(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db := existingTasksDB(t, path)
	defer db.Close()
	var ok bool
	if err := db.QueryRow(query, args...).Scan(&ok); err != nil || !ok {
		t.Fatalf("%s: %v, %v", query, ok, err)
	}
}

func TestSchedulerUpgradeRecovery(t *testing.T) {
	t.Setenv("TZ", "Europe/Moscow")
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base, bin := testutil.ShortDir(t), schedulerBin(t)
	p := paths.New(base)
	due := time.Now().UTC().Truncate(time.Minute).Add(-25 * time.Hour)
	seedBeforeScheduler(t, p.DB(), due)
	const list = "/api/agents/solo/schedules"
	d := startTasksAtReady(t, base, bin, Options{Modules: "off"})
	waitAnswer(t, d.p.Socket(), "GET", list, 503, "module_unavailable")
	waitLetter(t, d.p, "agent:solo", "system:schedule", "deadline")
	d.stop()
	files, err := filepath.Glob(p.DB() + ".pre-scheduler-*.db")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	schedulerCheck(t, files[0], `SELECT (SELECT count(*) FROM schedules)=4 AND (SELECT enabled FROM schedules WHERE id='notice') AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='scheduler_handover')`)
	schedulerCheck(t, p.DB(), `SELECT (SELECT count(*) FROM scheduler_handover)=4 AND (SELECT count(*) FROM mail WHERE sender='system:schedule')=1`)
	// Model an extended outage without waiting for a minute boundary.
	db := existingTasksDB(t, p.DB())
	if _, err := db.Exec("UPDATE module_disabled_periods SET disabled_at=? WHERE module='' AND enabled_at=''", store.FormatTime(due.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	db.Close()
	interruptScheduler(t, base, bin, "/handover/scheduler_handover/done")
	calendar := moduleDBPath(base, "scheduler")
	schedulerCheck(t, calendar, "SELECT (SELECT count(*) FROM schedules)=3 AND (SELECT count(*) FROM handover)=1")
	d = startTasksAtReady(t, base, bin, Options{})
	sock := d.p.Socket()
	raw := waitAnswer(t, sock, "GET", list+"/pending", 200, `"held"`)
	var reply struct{ Result schedulerproto.PendingResult }
	if err := json.Unmarshal([]byte(raw), &reply); err != nil || len(reply.Result.Items) != 2 {
		t.Fatal(raw, err)
	}
	for _, item := range reply.Result.Items {
		action, state := "cancel", "canceled"
		if item.ID == "held" {
			action, state = "run", "done"
		} else if item.Kind != "rrule" {
			t.Fatal(item)
		}
		for range 2 {
			body := workflowRequest(t, sock, "POST", list+"/"+item.ID+"/resolve", fmt.Sprintf(`{"action":%q}`, action))
			if !strings.Contains(body, `"state":"`+state+`"`) {
				t.Fatal(body)
			}
		}
	}
	waitAnswer(t, sock, "GET", list+"/pending", 200, `"items":[]`)
	waitAnswer(t, sock, "GET", list, 200, store.FormatTime(due.Add(48*time.Hour)))
	d.stop()
	schedulerCheck(t, p.DB(), `SELECT count(*)=2 AND sum(kind='held')=1 FROM mail WHERE sender='system:schedule'`)
	// Move the next period into the past during an ordinary stop.
	db = existingTasksDB(t, calendar)
	if _, err := db.Exec("UPDATE schedules SET next_fire_at=? WHERE id='repeat'", store.FormatTime(due.Add(24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	db.Close()
	interruptScheduler(t, base, bin, "/scheduler/mail")
	schedulerCheck(t, calendar, "SELECT phase='sending' FROM schedules WHERE id='repeat'")
	schedulerCheck(t, p.DB(), "SELECT count(*)=1 FROM mail WHERE kind='repeat'")
	d = startTasksAtReady(t, base, bin, Options{})
	waitAnswer(t, d.p.Socket(), "GET", list, 200, store.FormatTime(due.Add(48*time.Hour)))
	d.stop()
	schedulerCheck(t, p.DB(), `SELECT count(*)=3 AND sum(kind='repeat')=1 FROM mail WHERE sender='system:schedule'`)
	schedulerCheck(t, calendar, "SELECT enabled=0 FROM schedules WHERE id='quiet'")
	schedulerCheck(t, p.DB(), "SELECT count(*)=1 FROM module_effects WHERE occurrence=?", "schedule:repeat:"+store.FormatTime(due.Add(24*time.Hour)))

	// A second isolated installation recovers the untouched pre-upgrade data.
	restored := testutil.ShortDir(t)
	copyDB, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.New(restored).DB(), copyDB, 0600); err != nil {
		t.Fatal(err)
	}
	d = startTasksAtReady(t, restored, bin, Options{})
	waitAnswer(t, d.p.Socket(), "GET", list, 200, `"count":4`)
	waitAnswer(t, d.p.Socket(), "GET", list+"/pending", 200, `"items":[]`)
	waitLetter(t, d.p, "agent:solo", "system:schedule", "deadline")
	waitLetter(t, d.p, "agent:solo", "system:schedule", "held")
	waitLetter(t, d.p, "agent:solo", "system:schedule", "repeat")
	d.stop()
	schedulerCheck(t, d.p.DB(), "SELECT count(*)=3 FROM mail WHERE sender='system:schedule'")
}

func interruptScheduler(t *testing.T, base, bin, suffix string) {
	t.Helper()
	hit := make(chan struct{})
	signal := sync.OnceFunc(func() { close(hit) })
	d := startTasksAtReady(t, base, bin, Options{wrapCoreAPI: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, suffix) {
				next.ServeHTTP(w, r)
				return
			}
			// Commit in core, then withhold the response until shutdown.
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			if rec.Code != 200 {
				t.Errorf("%s: %d", suffix, rec.Code)
			}
			signal()
			<-r.Context().Done()
		})
	}})
	select {
	case <-hit:
	case <-time.After(10 * time.Second):
		t.Fatal("missing callback", suffix)
	}
	d.stop()
}
