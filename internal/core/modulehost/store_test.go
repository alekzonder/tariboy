package modulehost

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s := storetest.Open(t)
	return NewStore(s, func() time.Time { return time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC) })
}

func sampleRecord(name string) Record {
	return Record{
		Name: name, Version: "0.1.0", Types: []string{"mail-source", "mail-sink"},
		ProtocolVersion: 1, Exec: "echo.py", SourcePath: "/tmp/" + name,
		Mail:    MailCaps{Send: true, Receive: true},
		Enabled: true, State: "installed", Health: "{}",
	}
}

func TestUpsertGetListDelete(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	if err := s.Upsert(sampleRecord("echo")); err != nil {
		t.Fatal(err)
	}
	// Upsert again with a new version: idempotent, no duplicate row.
	r2 := sampleRecord("echo")
	r2.Version = "0.2.0"
	if err := s.Upsert(r2); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get("echo")
	if err != nil || !ok {
		t.Fatalf("get echo ok=%v err=%v", ok, err)
	}
	if got.Version != "0.2.0" || len(got.Types) != 2 || !got.Mail.Receive {
		t.Fatalf("record = %+v", got)
	}
	if got.InstalledAt == "" {
		t.Fatal("installed_at not stamped")
	}
	if err := s.Upsert(sampleRecord("other")); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Name != "echo" || list[1].Name != "other" {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if err := s.Delete("other"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get("other"); ok {
		t.Fatal("delete did not remove")
	}
}

func TestScanRecordRejectsMalformedJSON(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.Upsert(sampleRecord("echo"))
	// Corrupt the types JSON directly.
	if _, err := s.db.Exec(`UPDATE modules SET types='not json' WHERE name=?`, "echo"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("echo"); err == nil {
		t.Fatal("malformed types JSON should surface an error")
	}
}

func TestSetEnabledAndState(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.Upsert(sampleRecord("echo"))
	if err := s.SetEnabled("echo", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetState("echo", "running", `{"checked_at":"t"}`); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get("echo")
	if got.Enabled != false || got.State != "running" || got.Health != `{"checked_at":"t"}` {
		t.Fatalf("record = %+v", got)
	}
}

func TestSchedulerPermissions(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "scheduler", ProtocolVersion: 2}
	for _, bundled := range []bool{false, true} {
		wantPermissionDenied(t, CheckPermissions(m, bundled), "scheduler")
	}
	m.Permissions = []string{"scheduler.callbacks"}
	if err := checkPermissions(m, true, true); err != nil {
		t.Fatal(err)
	}
	m.Name = "reports"
	wantPermissionDenied(t, checkPermissions(m, true, true), "scheduler.callbacks")
}

func TestSchedulerPeriods(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := s.clock()
	s.clock = func() time.Time { return now }
	must(s.SetModulesOff(true))
	now = now.Add(time.Hour)
	must(s.SetModulesOff(true))
	must(s.SetModulesOff(false))
	r := sampleRecord("scheduler")
	r.Bundled = true
	r.installationID = "one"
	must(s.createSupervised(r))
	must(s.SetState(r.Name, "stopped", "{}"))
	must(s.SetEnabled(r.Name, false))
	now = now.Add(time.Hour)
	must(s.SetEnabled(r.Name, false))
	must(s.SetEnabled(r.Name, true))
	must(s.SetEnabled(r.Name, true))
	must(s.beginSupervisedRemoval(r))
	must(s.finishSupervisedRemoval(r))
	r.installationID = "two"
	now = now.Add(time.Hour)
	must(s.createSupervised(r))
	var count int
	must(s.db.QueryRow("SELECT count(*) FROM module_disabled_periods WHERE module IN ('','scheduler') AND (unixepoch(enabled_at)-unixepoch(disabled_at))=3600").Scan(&count))
	if count != 3 {
		t.Fatalf("got %d periods", count)
	}
	must(s.SetEnabled(r.Name, false))
	now = now.Add(-time.Hour)
	must(s.SetEnabled(r.Name, true))
	var start, end string
	must(s.db.QueryRow("SELECT disabled_at,enabled_at FROM module_disabled_periods WHERE module=? ORDER BY id DESC LIMIT 1", r.Name).Scan(&start, &end))
	if end != start {
		t.Fatalf("clock rollback: %s to %s", start, end)
	}
}

func TestSchedulerDiskRecord(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	r := sampleRecord("scheduler")
	if err := h.cfg.Store.Upsert(r); err != nil {
		t.Fatal(err)
	}
	wantPermissionDenied(t, h.checkCurrentRecord(r), "scheduler")
}

func TestGroupsProviderTrust(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "groups", ProtocolVersion: 2}
	for _, bundled := range []bool{false, true} {
		wantPermissionDenied(t, CheckPermissions(m, bundled), "groups")
	}
	h := moduleHost(t, nil)
	r := sampleRecord("groups")
	if err := h.cfg.Store.Upsert(r); err != nil {
		t.Fatal(err)
	}
	wantPermissionDenied(t, h.checkCurrentRecord(r), "groups")
}
