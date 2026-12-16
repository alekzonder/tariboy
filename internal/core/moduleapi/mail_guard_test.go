package moduleapi_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const addWorker = `INSERT INTO agents(name,image_ref,enabled,goal_enabled,created_at)
VALUES ('worker','i:1',1,1,'2026-01-01T00:00:00.000000000Z')`

type conditionalMail struct {
	*referenceFixture
	mail.Directory
	service     *mail.Mail
	cfg         moduleapi.Config
	resolved    func() error
	hooks       atomic.Int32
	lookups     atomic.Int32
	removing    atomic.Bool
	incarnation string
}

func (f *conditionalMail) AgentExists(name string) (bool, error) {
	f.lookups.Add(1)
	return name == "worker", nil
}
func (f *conditionalMail) InboxCap(name string) (int, error) {
	f.lookups.Add(1)
	if f.resolved != nil {
		return 1, f.resolved()
	}
	return 1, nil
}

func newConditionalMail(t *testing.T) *conditionalMail {
	t.Helper()
	f := &conditionalMail{referenceFixture: newReferenceFixture(t)}
	m, err := modulehost.ManifestOf(tasksmodule.ProcessManifest("1"))
	if err != nil {
		t.Fatal(err)
	}
	f.token = f.register(t, m)
	f.exec(t, addWorker)
	if err := f.st.DB.QueryRow("SELECT incarnation FROM agent_identities WHERE name='worker'").Scan(&f.incarnation); err != nil {
		t.Fatal(err)
	}
	f.service = mail.New(f.st, time.Now, f)
	f.service.SetWakeHook(func([]string) { f.hooks.Add(1) })
	f.service.SetEventHook(func(mail.Hint) { f.hooks.Add(1) })
	f.service.SetAuditHook(func(string, string, string) { f.hooks.Add(1) })
	f.cfg = moduleapi.Config{Tokens: f.tokens, Mail: f.service, DaemonDone: f.done, Removing: func(name string) bool { return name == "worker" && f.removing.Load() }}
	return f
}

func (f *conditionalMail) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := f.st.DB.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// Replace the SDK's serialized request at the socket so that duplicate keys,
// explicit nulls and malformed bodies reach the handler unchanged.
func (f *conditionalMail) post(t *testing.T, path, body string, status int, code string) string {
	t.Helper()
	handler := moduleapi.New(f.cfg)
	defer handler.StopOperations()
	reply := make(chan *httptest.ResponseRecorder, 1)
	client := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		reply <- rec
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}), f.token)
	var err error
	if path == "send" {
		_, err = client.SendMail(t.Context(), modproto.MailSendRequest{})
	} else {
		_, err = client.CloseMail(t.Context(), modproto.MailCloseRequest{})
	}
	select {
	case w := <-reply:
		if status != 200 && (strings.Contains(w.Body.String(), `"letter`) || strings.Contains(w.Body.String(), "restored")) && code != "inbox_full" {
			t.Fatalf("letter disclosed: %s", w.Body)
		}
		return string(checkReferenceReply(t, w, status, code))
	default:
		t.Fatalf("no response: %v", err)
		return ""
	}
}

func (f *conditionalMail) sendBody(key string) string {
	return fmt.Sprintf(`{"from":"system:goal","to":"agent:worker","kind":"task.goal","subject":"Goal T-1","text":"wake","idempotency_key":"task-goal:%s","if_goal":{"incarnation":"%s","goal_config_revision":0}}`, key, f.incarnation)
}

func closeBody(seq int64) string {
	return fmt.Sprintf(`{"kinds":["task.goal"],"to":"agent:worker","note":"iteration-end:i","if_recipient":{"source_seq":%d}}`, seq)
}

func (f *conditionalMail) seed(t *testing.T) {
	t.Helper()
	_, err := f.service.Send(mail.Letter{To: "agent:worker", From: "system:goal", Kind: "task.goal", Body: "restored", IdempotencyKey: "task-goal:duplicate"})
	if err != nil {
		t.Fatal(err)
	}
	f.hooks.Store(0)
}

func (f *conditionalMail) checkMail(t *testing.T, total, open int) {
	t.Helper()
	var n, unanswered int
	if err := f.st.DB.QueryRow("SELECT count(*), count(*) FILTER (WHERE answered_at='' AND dead_at='') FROM mail").Scan(&n, &unanswered); err != nil || n != total || unanswered != open {
		t.Fatalf("rows=%d open=%d want %d/%d err=%v", n, unanswered, total, open, err)
	}
}

func TestGuardedGoalMail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, query string }{
		{"replacement", `DELETE FROM agents WHERE name='worker';` + addWorker},
		{"deleted", "DELETE FROM agents"},
		{"removing", ""},
		{"revision", `UPDATE agents SET goal_config_revision=1`},
		{"goal disabled", `UPDATE agents SET goal_enabled=0`},
		{"disabled", `UPDATE agents SET enabled=0`},
		{"bare", `UPDATE agents SET image_ref='bare:latest'`},
	} {
		for _, key := range []string{"new", "duplicate"} {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				f := newConditionalMail(t)
				f.seed(t)
				// InboxCap is the final lookup before SendGuarded takes the writer.
				code := "goal_conflict"
				if tc.name == "removing" {
					code = "agent_removing"
					f.resolved = func() error { f.removing.Store(true); return nil }
				} else {
					f.resolved = func() error { _, err := f.st.DB.Exec(tc.query); return err }
				}
				f.post(t, "send", f.sendBody(key), 409, code)
				f.checkMail(t, 1, 1)
				if f.hooks.Load() != 0 {
					t.Fatal("refusal fired hooks")
				}
			})
		}
	}
}

func TestGuardedGoalMailCurrent(t *testing.T) {
	t.Parallel()
	f := newConditionalMail(t)
	body := f.sendBody("current")
	result := f.post(t, "send", body, 200, "")
	if !strings.Contains(result, `"body":"wake"`) || f.hooks.Swap(0) == 0 {
		t.Fatal("missing letter or hooks")
	}
	if duplicate := f.post(t, "send", body, 200, ""); duplicate != result || f.hooks.Load() != 0 {
		t.Fatal("duplicate did not return the same letter without side effects")
	}
	f.checkMail(t, 1, 1)
	f.post(t, "send", f.sendBody("full"), 409, "inbox_full")
	f.checkMail(t, 2, 1)
	f.post(t, "send", strings.Replace(body, "agent:worker", "agent:absent", 1), 400, "unknown_recipient")
}

func TestGuardedCloseMatching(t *testing.T) {
	t.Parallel()
	f := newConditionalMail(t)
	f.seed(t)
	f.exec(t, `UPDATE agent_identities SET event_after=41; UPDATE agents SET enabled=0`)
	for _, seq := range []int64{0, 40, 41} {
		if got := f.post(t, "close", closeBody(seq), 200, ""); got != `{"closed":0}` {
			t.Fatalf("obsolete close %d = %s", seq, got)
		}
	}
	f.checkMail(t, 1, 1)
	f.removing.Store(true)
	f.post(t, "close", closeBody(0), 409, "agent_removing")
	f.post(t, "close", closeBody(42), 409, "agent_removing")
	f.removing.Store(false)
	if got := f.post(t, "close", closeBody(42), 200, ""); got != `{"closed":1}` {
		t.Fatalf("current close = %s", got)
	}
	f.checkMail(t, 1, 0)
	// Recreate the same recipient and restore the same letter after a
	// successful close. A retry of that close must leave it untouched.
	f.exec(t, `DELETE FROM agents;`+addWorker+`;
 UPDATE agent_identities SET event_after=42;
 UPDATE mail SET answered_at='',close_note=''`)
	if got := f.post(t, "close", closeBody(42), 200, ""); got != `{"closed":0}` {
		t.Fatalf("restored recipient = %s", got)
	}
	f.checkMail(t, 1, 1)
	f.exec(t, `DELETE FROM agents`)
	if got := f.post(t, "close", closeBody(42), 200, ""); got != `{"closed":0}` {
		t.Fatalf("missing recipient = %s", got)
	}
	f.checkMail(t, 1, 1)
}

func TestConditionalMailFailedRead(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"DELETE FROM agent_identities", "DROP TABLE agent_identities"} {
		f := newConditionalMail(t)
		f.seed(t)
		f.exec(t, query)
		f.post(t, "send", f.sendBody("duplicate"), 500, "internal")
		f.post(t, "close", closeBody(0), 500, "internal")
		f.checkMail(t, 1, 1)
	}
}

func TestConditionalMailAccess(t *testing.T) {
	t.Parallel()
	f := newConditionalMail(t)
	f.seed(t)
	f.lookups.Store(0)
	embedded := f.token
	for _, tc := range []struct{ path, permission string }{
		{"send", "agents.fields"}, {"send", "agents.read"}, {"send", "mail.send"}, {"send", "field"}, {"send", "sender"}, {"send", "kind"},
		{"close", "agents.read"}, {"close", "mail.close"}, {"close", "kind"},
	} {
		id := moduleapitest.TasksIdentity()
		switch tc.permission {
		case "field":
			id.AgentFields = nil
		case "sender":
			id.Senders = nil
		case "kind":
			id.Kinds = nil
		default:
			id.Permissions = slices.DeleteFunc(id.Permissions, func(p string) bool { return p == tc.permission })
		}
		var err error
		f.token, err = f.tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		body := closeBody(0)
		if tc.path == "send" {
			body = f.sendBody("duplicate")
		}
		f.post(t, tc.path, body, 403, "forbidden")
	}
	f.token = embedded
	body := f.sendBody("duplicate")
	f.post(t, "send", strings.Replace(body, "system:goal", "system:tasks", 1), 403, "forbidden")
	f.post(t, "send", strings.Replace(body, "task.goal", "task.assigned", 1), 403, "forbidden")
	f.post(t, "send", f.sendBody(strings.Repeat("x", 257)), 400, "bad_idempotency_key")
	f.post(t, "close", strings.Replace(closeBody(0), "iteration-end:i", "", 1), 400, "invalid_argument")
	f.post(t, "close", strings.Replace(closeBody(0), "task.goal", "other.kind", 1), 403, "forbidden")
	f.cfg.KindOwner = func(string) (string, bool) { return "other", true }
	f.post(t, "send", body, 403, "forbidden")
	f.cfg.KindOwner = nil
	f.cfg.Mail = struct{ moduleapi.Sender }{f.service}
	f.post(t, "send", body, 503, "unavailable")
	f.post(t, "close", closeBody(0), 503, "unavailable")
	f.cfg.Mail = f.service
	f.cfg.Removing = nil
	f.post(t, "send", body, 503, "unavailable")
	f.post(t, "close", closeBody(0), 503, "unavailable")
	if n := f.lookups.Load(); n != 0 {
		t.Fatalf("denied calls performed %d agent lookups", n)
	}
	f.checkMail(t, 1, 1)
}

func TestConditionalMailBounds(t *testing.T) {
	t.Parallel()
	f := newConditionalMail(t)
	for _, tc := range []struct{ path, body, field string }{{"send", f.sendBody("one"), "if_goal"}, {"close", closeBody(1), "if_recipient"}} {
		bad := strings.Replace(tc.body, `"to"`, `"TO":"agent:worker","to"`, 1)
		f.post(t, tc.path, bad, 400, "bad_json")
		f.post(t, tc.path, tc.body+"{}", 400, "bad_json")
		f.post(t, tc.path, strings.Replace(tc.body, tc.field, strings.ToUpper(tc.field), 1), 400, "bad_json")
		padded := tc.body + strings.Repeat(" ", (1<<20)-len(tc.body))
		f.post(t, tc.path, padded+" ", 413, "too_large")
		f.post(t, tc.path, padded, 200, "")
	}
	f.checkMail(t, 1, 0)
}

func TestConditionalMailWriterAdmission(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"send", "close"} {
		for _, reason := range []string{"revoked", "daemon", "operations", "request", "restore", "removing"} {
			t.Run(path+"/"+reason, func(t *testing.T) {
				f := newConditionalMail(t)
				f.seed(t)
				handler := moduleapi.New(f.cfg)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				body := closeBody(41)
				if path == "send" {
					body = f.sendBody("duplicate")
				}
				req := httptest.NewRequestWithContext(ctx, "POST", modproto.APIPrefix+"mail/"+path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+f.token)
				tx, err := f.st.DB.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				waits := f.st.DB.Stats().WaitCount
				w := httptest.NewRecorder()
				finished := make(chan struct{})
				go func() { defer close(finished); handler.ServeHTTP(w, req) }()
				if !testutil.WaitFor(5*time.Second, func() bool { return f.st.DB.Stats().WaitCount > waits }) {
					t.Fatal("mail did not queue for writer")
				}
				status, code := 503, "unavailable"
				switch reason {
				case "revoked":
					f.tokens.Revoke(f.token)
					status, code = 401, "unauthorized"
				case "daemon":
					close(f.done)
				case "operations":
					handler.StopOperations()
				case "request":
					cancel()
				case "removing":
					f.removing.Store(true)
					status, code = 409, "agent_removing"
				case "restore":
					if _, err := tx.Exec("DELETE FROM agents;" + addWorker + ";UPDATE agent_identities SET event_after=41"); err != nil {
						t.Fatal(err)
					}
					status, code = 409, "goal_conflict"
					if path == "close" {
						status, code = 200, ""
					}
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				<-finished
				result := checkReferenceReply(t, w, status, code)
				if status == 200 && string(result) != `{"closed":0}` {
					t.Fatalf("obsolete close: %s", result)
				}
				f.checkMail(t, 1, 1)
			})
		}
	}
}

func TestGoalSendEmbeddedContract(t *testing.T) {
	t.Parallel()
	f := newConditionalMail(t)
	body := strings.Split(f.sendBody("one"), `,"if_goal":`)[0] + "}"
	f.post(t, "send", body, 400, "bad_request")
	f.post(t, "send", strings.Replace(body, "system:goal", "system:tasks", 1), 400, "bad_request")
	if f.lookups.Load() != 0 {
		t.Fatal("missing condition reached the directory")
	}
	ordinary := strings.NewReplacer("system:goal", "system:tasks", "task.goal", "task.assigned", "task-goal:one", "tn-one").Replace(body)
	f.post(t, "send", ordinary, 200, "")
	// Re-minting even the resolved embedded identity makes an ordinary v1 token.
	id, ok := f.tokens.Resolve(f.token)
	if !ok {
		t.Fatal("missing embedded identity")
	}
	var err error
	f.token, err = f.tokens.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	f.post(t, "send", body, 409, "inbox_full")
	f.checkMail(t, 2, 1)
}
