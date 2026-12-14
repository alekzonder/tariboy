package tasksmodule

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

const oldClose = `{"kinds":["task.goal","task.assigned","task.answered"],"to":"agent:worker","data":{"task_key":"T-1"},"created_before":"2026-09-03T12:00:00Z","note":"iteration-end:iter"}`

func putClose(t *testing.T, st *taskstest.Store, raw string) int64 {
	t.Helper()
	res, err := st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'original','')`, raw)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The first intent can predate iteration.finished itself. Even if a complete
// log has one exact match, it can belong to the replacement.
func TestLegacyCloseEvidence(t *testing.T) {
	t.Parallel()
	for _, earlier := range []bool{false, true} {
		t.Run(fmt.Sprintf("eventsBeforeReplacement=%t", earlier), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "tasks.db")
			private := taskstest.OpenAt(t, path)
			corePath := filepath.Join(t.TempDir(), "core.db")
			st := storetest.OpenAt(t, corePath)
			at := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			clock := func() time.Time { return at }
			replace := func() {
				t.Helper()
				if _, err := st.DB.Exec(`DELETE FROM agents WHERE name='worker';
					INSERT INTO agents(name,image_ref,enabled,created_at) VALUES ('worker','i:1',0,'2026-09-03T11:00:00.000000000Z')`); err != nil {
					t.Fatal(err)
				}
			}
			replace()
			first := putClose(t, private, oldClose)
			if earlier {
				for range 2 {
					e := recordFinished(t, st, "iter", at)
					putClose(t, private, strings.TrimSuffix(oldClose, "}")+fmt.Sprintf(`,"if_recipient":{"source_seq":%d}}`, e.Seq))
				}
			}
			replace()
			current := recordFinished(t, st, "iter", at)
			last := putClose(t, private, oldClose)
			putClose(t, private, strings.Replace(oldClose, "agent:worker", "agent:absent", 1))
			m := mail.New(st, clock, goalDirectory{st})
			letters, err := m.Send(mail.Letter{To: "agent:worker", From: SenderGoal, Kind: KindGoal, Body: "work", Data: map[string]any{"task_key": "T-1"}})
			if err != nil || len(letters) != 1 {
				t.Fatalf("send: %v, %v", letters, err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}

			if err := private.Close(); err != nil {
				t.Fatal(err)
			}
			private = taskstest.OpenAt(t, path)
			st, err = store.Open(corePath)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			m = mail.New(st, clock, goalDirectory{st})
			client := moduleapitest.NewCore(t, st, m, moduleapitest.TasksIdentity()).(*modkit.Client)
			r := openTestRuntime(t, runtimeTestConfigFor(t, private))
			r.Bind(ctx, ctx, client)
			v, err := client.Agent(ctx, "worker")
			if err != nil || v.Enabled || v.EventAfter != current.Seq-1 {
				t.Fatalf("replacement %+v, %v", v, err)
			}
			if err := r.service.SaveEventCursor("iteration", 1); err != nil {
				t.Fatal(err)
			}
			for attempt := 1; attempt <= 2; attempt++ {
				n, err := r.service.FlushMailCloses(ctx)
				want := 0
				if attempt == 1 {
					want = int(last - first)
				}
				if err != nil || n != want {
					t.Errorf("attempt %d ran %d, want %d: %v", attempt, n, want, err)
				}
				if got, _, err := m.Show("agent:worker", letters[0].ID); err != nil || !got.Open() {
					t.Errorf("replacement letter %+v, %v", got, err)
				}
				for _, id := range []int64{first, last} {
					var attempts int
					var raw, created, reason string
					err := private.Reader().QueryRow(`SELECT request,created_at,attempts,last_error FROM task_mail_close_outbox WHERE id=?`, id).Scan(&raw, &created, &attempts, &reason)
					if err != nil || raw != oldClose || created != "original" || attempts != attempt || reason != "iteration close recipient lifetime unknown" {
						t.Fatalf("intent %d: %q, %q, %d, %q, %v", id, raw, created, attempts, reason, err)
					}
				}
				if cursor, err := r.service.EventCursor("iteration"); err != nil || cursor != 1 {
					t.Fatalf("cursor %d, %v", cursor, err)
				}
				if _, err := private.DB.Exec("UPDATE task_mail_close_outbox SET next_attempt_at=''"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestLegacyCloseRegistry(t *testing.T) {
	t.Parallel()
	const lifetime = `"incarnation":"0123456789abcdef0123456789abcdef","event_after":0`
	for _, tc := range []struct {
		status      int
		list, reply string
		ran         int
	}{
		{200, `[]`, `{"closed":0}`, 2},
		{200, `[]`, `{"closed":1}`, 0},
		{200, `[]`, `{}`, 0},
		{200, `null`, "", 0},
		{200, `[{}]`, "", 0},
		{200, `[{"name":"other"}]`, "", 0},
		{200, `[{"name":"other"},{"name":"other"}]`, "", 0},
		{206, `[]`, "", 0},
		{200, `[{"name":"worker","name":"other",` + lifetime + `}]`, "", 0},
		{200, `[{"name":"worker","Name":"other",` + lifetime + `}]`, "", 0},
		{200, `[{"name":"other","future":{},` + lifetime + `}]`, `{"closed":0}`, 2},
	} {
		t.Run(fmt.Sprintf("%d/%s%s", tc.status, tc.list, tc.reply), func(t *testing.T) {
			st := taskstest.Open(t)
			var reads, closes atomic.Int32
			client := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := context.WithTimeout(r.Context(), time.Second)
				defer cancel()
				if _, err := st.DB.ExecContext(ctx, "SELECT 1"); err != nil {
					t.Errorf("writer held: %v", err)
				}
				switch r.URL.Path {
				case "/api/module/v1/agents":
					reads.Add(1)
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, `{"ok":true,"result":%s}`, tc.list)
				case "/api/module/v1/mail/close":
					closes.Add(1)
					var req modproto.MailCloseRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.IfRecipient == nil || req.IfRecipient.SourceSeq != 0 {
						t.Errorf("request %+v, %v", req, err)
					}
					reply := tc.reply
					if reply == "" {
						// A misleading registry must never reach this success.
						reply = `{"closed":0}`
					}
					fmt.Fprintf(w, `{"ok":true,"result":%s}`, reply)
				default:
					t.Errorf("unexpected call %s", r.URL)
				}
			}), "test")
			svc := tasks.NewService(st.DB, "customer", time.Now)
			svc.SetReader(st.Reader())
			svc.SetMailroom(client)
			svc.SetLegacyCloseResolver(legacyCloseResolver(client))
			for range 2 {
				putClose(t, st, oldClose)
			}
			n, err := svc.FlushMailCloses(t.Context())
			if err != nil || n != tc.ran || reads.Load() != 1 || (tc.reply == "" && closes.Load() != 0) || (tc.reply != "" && closes.Load() != 2) {
				t.Fatalf("ran %d, reads %d, closes %d, %v", n, reads.Load(), closes.Load(), err)
			}
			var pending int
			if err := st.DB.QueryRow(`SELECT count(*) FROM task_mail_close_outbox WHERE attempts=1 AND request=? AND last_error!=''`, oldClose).Scan(&pending); err != nil || pending != 2-tc.ran {
				t.Fatalf("pending %d, %v", pending, err)
			}
		})
	}
}
