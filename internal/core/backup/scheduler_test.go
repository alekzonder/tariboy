package backup

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

const archivedRule = "DTSTART;TZID=Europe/Moscow:20261018T000000\nRRULE:FREQ=DAILY;BYHOUR=10;BYMINUTE=30;BYSECOND=0"

func TestSchedulerExport(t *testing.T) {
	s, _ := seed(t)
	if _, err := s.DB.Exec("UPDATE agents SET schedule_rrule=?", archivedRule); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE schedules SET correlation_id=NULL WHERE id='bot-sch-b'"); err != nil {
		t.Fatal(err)
	}
	tables, err := dumpTables(s.DB, "bot", Options{IncludeSecrets: true}, backupTables)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tables["agents"][0]["schedule_rrule"]; ok || len(tables["schedules"]) != 1 || tables["schedules"][0]["id"] != "bot-sch-a" {
		t.Fatal("core exported module state")
	}
}

func TestSchedulerRestore(t *testing.T) {
	s, dir := seed(t)
	meta, files := builtMeta(t, s, dir)
	meta.Tables["agents"][0]["schedule_rrule"] = archivedRule
	row := map[string]any{
		"id": "sch-bot-1", "agent": "bot", "spec": "0 8 * * *", "kind": "cron", "enabled": 1,
		"recipient": "agent:bot", "message_template": "{}", "correlation_id": nil,
		"next_fire_at": "2030-01-01T08:00:00Z", "created_at": "2026-01-01T00:00:00Z",
	}
	meta.Tables["schedules"] = append(meta.Tables["schedules"], row)
	restore := func(t *testing.T, available bool) *fakeModules {
		dst := storetest.Open(t)
		mods := &fakeModules{available: map[string]bool{"scheduler": available}}
		res, err := Restore(bytes.NewReader(archiveWithFiles(t, meta, files)), dst, t.TempDir(), RestoreOptions{NewName: "clone", Modules: mods})
		if err != nil {
			t.Fatal(err)
		}
		if available && len(res.Skipped) != 0 || !available && !slices.Equal(res.Skipped, []string{"scheduler"}) {
			t.Fatalf("skipped %v", res.Skipped)
		}
		if countRows(t, dst, "SELECT COUNT(*) FROM schedules") != 2 ||
			countRows(t, dst, "SELECT COUNT(*) FROM schedules WHERE recipient='agent:clone'") != 2 ||
			countRows(t, dst, "SELECT COUNT(*) FROM agents WHERE schedule_rrule=''") != 1 {
			t.Fatal("calendar data in core")
		}
		if available {
			var inc string
			if err := dst.DB.QueryRow("SELECT incarnation FROM agent_identities WHERE name='clone'").Scan(&inc); err != nil || inc == "" || mods.imports["scheduler"].Incarnation != inc {
				t.Fatalf("wrong incarnation %q, %v", inc, err)
			}
		}
		return mods
	}
	t.Run("offline", func(t *testing.T) { restore(t, false) })
	check := func(t *testing.T) {
		req := restore(t, true).imports["scheduler"]
		if req.Agent != "clone" || req.OldName != "bot" || !jsonEqual(req.LegacyTables["schedules"], []map[string]any{row}) || !jsonEqual(req.LegacyTables["rules"], []map[string]any{{"agent": "bot", "spec": archivedRule}}) {
			t.Fatalf("unexpected import %+v", req)
		}
	}
	t.Run("previous", check)
	delete(row, "recipient")
	row["channel"] = "agent:bot:inbox"
	deadline := meta.Tables["schedules"][0]
	delete(deadline, "recipient")
	deadline["channel"] = "agent:bot:inbox"
	t.Run("channel", check)
	var inc string
	if err := s.DB.QueryRow("SELECT incarnation FROM agent_identities WHERE name='bot'").Scan(&inc); err != nil {
		t.Fatal(err)
	}
	meta.Modules = map[string]json.RawMessage{"scheduler": json.RawMessage(`{"owner":{"agent":"bot","incarnation":"` + inc + `"},"letters":[]}`)}
	t.Run("current offline", func(t *testing.T) { restore(t, false) })
	t.Run("current", func(t *testing.T) {
		req := restore(t, true).imports["scheduler"]
		if len(req.LegacyTables) > 0 || !bytes.Equal(compactJSON(t, req.Data), meta.Modules["scheduler"]) {
			t.Fatalf("unexpected import %+v", req)
		}
	})
	row["unexpected"] = true
	dst := storetest.Open(t)
	if _, err := Restore(bytes.NewReader(archiveWithFiles(t, meta, files)), dst, t.TempDir(), RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "unexpected") || countRows(t, dst, "SELECT COUNT(*) FROM agents") != 0 {
		t.Fatalf("invalid calendar row: %v", err)
	}
}

func TestSchedulerDeadlineRename(t *testing.T) {
	s, dir := seed(t)
	meta, files := builtMeta(t, s, dir)
	if _, err := Restore(bytes.NewReader(archiveWithFiles(t, meta, files)), s, dir, RestoreOptions{NewName: "clone"}); err != nil {
		t.Fatal(err)
	}
	var tmpl string
	if err := s.DB.QueryRow("SELECT message_template FROM schedules WHERE recipient='agent:clone' AND correlation_id='clone-request-a'").Scan(&tmpl); err != nil || !strings.Contains(tmpl, `"request_id":"clone-request-a"`) || !strings.Contains(tmpl, "Your request clone-request-a to") {
		t.Errorf("template %q, %v", tmpl, err)
	}
	m := mail.New(s, clk, nil)
	m.SetDeadlines(schedule.Deadlines{Store: schedule.NewStore(s, clk)})
	if _, err := m.Close("user:customer", "clone-request-a", "done"); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT COUNT(*) FROM schedules WHERE agent='clone' AND enabled=1") != 1 || countRows(t, s, "SELECT COUNT(*) FROM schedules WHERE agent='bot' AND enabled=1") != 2 {
		t.Fatal("wrong deadline cancellation")
	}
}

func TestSchedulerBackupPending(t *testing.T) {
	s, dir := seed(t)
	build := func(mods ModuleExporter) error {
		_, err := Build(&bytes.Buffer{}, s, dir, "bot", Options{Modules: mods}, clk)
		return err
	}
	if _, err := s.DB.Exec(`INSERT INTO scheduler_handover
		SELECT name, 'old', '', 'rrule', ?, '', '', '', 1, '' FROM agent_identities WHERE name='bot'`, archivedRule); err != nil {
		t.Fatal(err)
	}
	if err := build(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE scheduler_handover SET incarnation=(SELECT incarnation FROM agent_identities WHERE name='bot')`); err != nil {
		t.Fatal(err)
	}
	if err := build(nil); err == nil || !strings.Contains(err.Error(), "scheduler") {
		t.Fatalf("missing scheduler export: %v", err)
	}
	if err := build(&fakeModules{export: map[string]json.RawMessage{"scheduler": json.RawMessage(`{"rule":"FREQ=DAILY"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkHandoverDone(s.DB, "scheduler_handover", "scheduler", clk()); err != nil {
		t.Fatal(err)
	}
	if err := build(nil); err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerBackupEffect(t *testing.T) {
	s, dir := seed(t)
	mods := &fakeModules{export: map[string]json.RawMessage{"scheduler": json.RawMessage(`{"letters":[{"schedule":{"enabled":false}}]}`)}}
	mods.onExport = func() {
		if _, err := s.DB.Exec(`INSERT INTO module_effects
			SELECT 'scheduler', incarnation, 'mail', 'schedule:one:now', 'digest' FROM agent_identities WHERE name='bot'`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Build(&bytes.Buffer{}, s, dir, "bot", Options{Modules: mods}, clk); err == nil || !strings.Contains(err.Error(), "changed during backup") {
		t.Fatalf("effect during export: %v", err)
	}
	mods.onExport = func() {
		if _, err := s.DB.Exec(`INSERT INTO module_effects VALUES ('scheduler', 'other', 'mail', 'schedule:one:now', 'digest')`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Build(&bytes.Buffer{}, s, dir, "bot", Options{Modules: mods}, clk); err != nil {
		t.Fatal(err)
	}
}
