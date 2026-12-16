package scheduler

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func TestCalendar(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	clock := func() time.Time { return now }
	s, err := Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	const prefix = "sch-alice-20260101000000-"
	// The core retains the original row and allocates the next numeric ID for a deadline.
	const migrated = prefix + "000000001"
	const deadline = prefix + "000000002"
	if _, err := s.db.Exec(`INSERT INTO schedules (`+columns+`) VALUES ('alice','one',?,'oneshot','2026-01-01T00:00:00Z','agent:bob','{}',?,0,?)`, migrated, modkit.FormatTime(now), modkit.FormatTime(now)); err != nil {
		t.Fatal(err)
	}
	sch := Schedule{Agent: "alice", Incarnation: "one", Recipient: p.RecipientForChannel("alice", "agent:bob:inbox"), Kind: "cron", Spec: "*/5 * * * *"}
	first, err := s.Add(sch)
	if err != nil || first.Recipient != "agent:bob" || first.NextFireAt != modkit.FormatTime(now.Add(5*time.Minute)) || first.ID == deadline || first.ID != prefix+"m000000001" {
		t.Fatalf("first: %+v %v", first, err)
	}
	if err := s.Cancel("alice", "two", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.Cancel("alice", "one", first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	rows, err := s.List("alice", "one")
	if err != nil || len(rows) != 1 || rows[0].ID != migrated {
		t.Fatalf("migrated row: %+v %v", rows, err)
	}
	sch.Kind, sch.Spec = "oneshot", "2026-01-01T04:00:00+04:00"
	second, err := s.Add(sch)
	if err != nil || second.ID == first.ID || second.ID != prefix+"m000000002" {
		t.Fatalf("second: %+v %v", second, err)
	}
	due, err := s.DueBefore(now)
	if err != nil || len(due) != 1 || due[0] != second {
		t.Fatalf("due: %+v %v", due, err)
	}
	rule, err := s.SetRule("alice", "one", "FREQ=DAILY")
	if err != nil || !strings.Contains(rule.Text, "BYSECOND=0") || rule.Revision == "" {
		t.Fatalf("rule: %+v %v", rule, err)
	}
	if _, err = s.SetRule("alice", "one", "bad"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if other, err := s.Rule("alice", "two"); err != nil || other.Text != "" {
		t.Fatalf("other: %+v %v", other, err)
	}
	if empty, err := s.SetRule("alice", "one", ""); err != nil || empty.Text != "" || empty.Revision == rule.Revision {
		t.Fatalf("clear: %+v %v", empty, err)
	}
}

func TestImportInterrupted(t *testing.T) {
	// Keep the socket below the platform path limit even with long TMPDIRs.
	dir, err := os.MkdirTemp("/tmp", "calendar-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "core")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	const first = `{"agent":"alice","incarnation":"one","id":"a","kind":"oneshot","spec":"2026-01-01T00:00:00Z","recipient":"agent:bob","message_template":"{}","next_fire_at":"2026-01-01T00:00:00.000000000Z","enabled":0,"created_at":"2025-01-01T00:00:00.000000000Z"}`
	const rule = `{"agent":"alice","incarnation":"one","id":"","kind":"rrule","spec":"DTSTART;TZID=Asia/Tokyo:20260101T000000\nRRULE:FREQ=DAILY;BYSECOND=0","recipient":"","message_template":"","next_fire_at":"","enabled":1,"created_at":""}`
	var reads, acks atomic.Int32
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if acks.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"ok":true,"result":{"rows":[],"next":0,"more":false,"done":true}}`)
			return
		}
		n := reads.Add(1)
		if n == 4 {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"ok":false,"error":{"code":"handover_restarted","message":"restart"}}`)
			return
		}
		if r.URL.Query().Get("after") == "1" {
			row := rule
			if n == 2 {
				row = first
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"rows":[%s],"next":2,"more":false,"done":false}}`, row)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"rows":[%s],"next":1,"more":true,"done":false}}`, first)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	core := modkit.NewClient(socket, "token")
	for attempt := range 4 {
		s, err := Open(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.ImportLegacy(t.Context(), core)
		if (err != nil) != (attempt < 2) {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		rows, err := s.List("alice", "one")
		if err != nil {
			t.Fatal(err)
		}
		if attempt == 0 {
			if len(rows) != 0 || acks.Load() != 0 {
				t.Fatal("partial import")
			}
		} else {
			if len(rows) != 1 || rows[0].ID != "a" || rows[0].Enabled || rows[0].CreatedAt != "2025-01-01T00:00:00.000000000Z" {
				t.Fatal(rows)
			}
			got, err := s.Rule("alice", "one")
			if err != nil || !strings.HasPrefix(got.Text, "DTSTART;TZID=Asia/Tokyo:") {
				t.Fatalf("rule: %+v %v", got, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 6 || acks.Load() != 3 {
		t.Fatalf("reads %d acks %d", reads.Load(), acks.Load())
	}
}
