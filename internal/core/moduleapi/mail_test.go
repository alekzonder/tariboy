package moduleapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// kindsModule is module() with the mail kinds script.result and script.notice.
func kindsModule(perms ...string) modulehost.Identity {
	id := module(perms...)
	id.Kinds = []string{"script.result", "script.notice"}
	return id
}

// mailFixture is the API over a real mail service.
type mailFixture struct {
	api  *API
	mail *mail.Mail
	reg  *modulehost.TokenRegistry
}

func newMailFixture(t *testing.T) *mailFixture {
	t.Helper()
	s := storetest.Open(t)
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	m := mail.New(s, func() time.Time {
		now = now.Add(time.Second)
		return now
	}, capDirectory{})
	reg := modulehost.NewTokenRegistry(nil)
	return &mailFixture{api: New(Config{Tokens: reg, Mail: m, Addresses: m, Log: quiet()}), mail: m, reg: reg}
}

func (f *mailFixture) token(t *testing.T, id modulehost.Identity) string {
	t.Helper()
	tok, err := f.reg.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (f *mailFixture) send(t *testing.T, l mail.Letter) mail.Letter {
	t.Helper()
	out, err := f.mail.Send(l)
	if err != nil || len(out) != 1 {
		t.Fatalf("send = %v, %v", out, err)
	}
	return out[0]
}

func wantErr(t *testing.T, name string, rr *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rr.Code != status || errCode(t, rr) != code {
		t.Errorf("%s = %d %s; want %d %s", name, rr.Code, rr.Body, status, code)
	}
}

func TestMailSendAsPrincipal(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	rec := &recorder{}
	a := New(Config{Tokens: reg, Mail: rec, Log: quiet()})
	without, _ := reg.Mint(module(modproto.PermMailSend))
	with, _ := reg.Mint(module(modproto.PermMailSend, modproto.PermMailSendAs))
	for _, from := range []string{"agent:dev", "user:customer"} {
		body, _ := json.Marshal(modproto.MailSendRequest{From: from, To: "agent:alice", Text: "x"})
		rec.letters = nil
		rr := call(a, "POST", "/api/module/v1/mail/send", without, string(body))
		wantErr(t, "send as "+from+" without mail.send_as", rr, 403, "forbidden")
		if !strings.Contains(rr.Body.String(), "module scripts may not send as "+from) || len(rec.letters) != 0 {
			t.Errorf("send as %s without mail.send_as: %s, letters %v", from, rr.Body, rec.letters)
		}
		rr = call(a, "POST", "/api/module/v1/mail/send", with, string(body))
		if rr.Code != 200 || len(rec.letters) != 1 || rec.letters[0].From != from {
			t.Errorf("send as %s with mail.send_as = %d %s, letters %v", from, rr.Code, rr.Body, rec.letters)
		}
	}
	// mail.send_as covers agents and users, not another module or system sender.
	for _, from := range []string{"module:echo", "system:other", "agent:", "user:"} {
		body, _ := json.Marshal(modproto.MailSendRequest{From: from, To: "agent:alice", Text: "x"})
		wantErr(t, "send as "+from, call(a, "POST", "/api/module/v1/mail/send", with, string(body)), 403, "forbidden")
	}
}

func TestMailSendAsMissingAgent(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, module(modproto.PermMailSend, modproto.PermMailSendAs))
	body, _ := json.Marshal(modproto.MailSendRequest{From: "agent:ghost", To: "user:customer", Text: "x"})
	wantErr(t, "send as a missing agent", call(f.api, "POST", "/api/module/v1/mail/send", tok, string(body)), 400, "unknown_sender")
}

func TestMailSendAnswersLetters(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, module(modproto.PermMailSend, modproto.PermMailSendAs))
	body, _ := json.Marshal(modproto.MailSendRequest{From: "agent:alice", To: "user:customer", Subject: "s",
		Text: "t", Kind: "script.result", Data: map[string]any{"k": "v"}})
	rr := call(f.api, "POST", "/api/module/v1/mail/send", tok, string(body))
	var env struct {
		Result modproto.MailSendResponse `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || rr.Code != 200 || len(env.Result.Letters) != 1 {
		t.Fatalf("send = %d %s (%v)", rr.Code, rr.Body, err)
	}
	if l := env.Result.Letters[0]; l.ID == "" || l.From != "agent:alice" || l.To != "user:customer" ||
		l.Kind != "script.result" || !l.NeedsReply || l.Data["k"] != "v" || l.CreatedAt == "" {
		t.Fatalf("letter = %+v", l)
	}
}

// TestModprotoLetterReadsMailLetter marshals a mail.Letter and reads it as a
// modproto.Letter: every field of modproto.Letter carries the value of the
// mail.Letter field with the same JSON name.
func TestModprotoLetterReadsMailLetter(t *testing.T) {
	t.Parallel()
	src := mail.Letter{ID: "m-1", Seq: 7, From: "agent:alice", To: "user:customer", Subject: "s", Body: "b",
		Kind: "task.question", Data: map[string]any{"task_key": "OPS-1"}, NeedsReply: true, InReplyTo: "m-0",
		Deadline: "d", CreatedAt: "c", ReadAt: "r", AnsweredAt: "a", AnswerID: "m-2", CloseNote: "n",
		Attempts: 3, DeadAt: "x", DeadReason: "queue_limit", ProducedInIteration: "it", Instant: true,
		InstantState: "read", InstantIteration: "it", InstantAt: "ia"}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	var got modproto.Letter
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	srcByName := map[string]reflect.Value{}
	sv := reflect.ValueOf(src)
	for i, f := range reflect.VisibleFields(sv.Type()) {
		srcByName[strings.Split(f.Tag.Get("json"), ",")[0]] = sv.Field(i)
	}
	gv := reflect.ValueOf(got)
	for i, f := range reflect.VisibleFields(gv.Type()) {
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		want, ok := srcByName[name]
		if !ok {
			t.Errorf("modproto.Letter.%s: mail.Letter has no JSON field %q", f.Name, name)
			continue
		}
		if !reflect.DeepEqual(gv.Field(i).Interface(), want.Interface()) {
			t.Errorf("modproto.Letter.%s = %v; want %v", f.Name, gv.Field(i).Interface(), want.Interface())
		}
	}
}

func TestMailClose(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, kindsModule(modproto.PermMailClose))
	noPerm := f.token(t, kindsModule(modproto.PermMailSend))
	result := func() mail.Letter {
		return f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Kind: "script.result", Body: "r",
			NeedsReply: true, Data: map[string]any{"run": "r-1"}})
	}
	r1, r2 := result(), result()
	other := f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Kind: "task.question", Body: "q",
		NeedsReply: true, Data: map[string]any{"run": "r-1"}})
	closeCall := func(token string, req any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(req)
		return call(f.api, "POST", "/api/module/v1/mail/close", token, string(body))
	}
	wantErr(t, "close without mail.close", closeCall(noPerm, modproto.MailCloseRequest{Kinds: []string{"script.result"}, Note: "x"}), 403, "forbidden")
	rr := closeCall(tok, modproto.MailCloseRequest{Kinds: []string{"task.question"}, Note: "x"})
	wantErr(t, "close of a foreign kind", rr, 403, "forbidden")
	if !strings.Contains(rr.Body.String(), "task.question") {
		t.Errorf("the refusal does not name the kind: %s", rr.Body)
	}
	for name, req := range map[string]modproto.MailCloseRequest{
		"neither ids nor kinds": {To: "user:customer", Note: "x"},
		"bad data key":          {Kinds: []string{"script.result"}, Data: map[string]string{"Run": "r-1"}, Note: "x"},
		"no note":               {Kinds: []string{"script.result"}},
		"long note":             {Kinds: []string{"script.result"}, Note: strings.Repeat("n", 201)},
		"bad created_before":    {Kinds: []string{"script.result"}, CreatedBefore: "yesterday", Note: "x"},
		"zero created_before":   {Kinds: []string{"script.result"}, CreatedBefore: "0001-01-01T00:00:00Z", Note: "x"},
		"empty author":          {Kinds: []string{"script.result"}, Author: []string{"module:echo", ""}, Note: "x"},
	} {
		wantErr(t, name, closeCall(tok, req), 400, "invalid_argument")
	}
	if rr := call(f.api, "POST", "/api/module/v1/mail/close", tok, `{`); rr.Code != 400 {
		t.Errorf("bad json = %d %s", rr.Code, rr.Body)
	}

	closed := func(req modproto.MailCloseRequest) int {
		t.Helper()
		rr := closeCall(tok, req)
		var env struct {
			Result modproto.MailCloseResponse `json:"result"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || rr.Code != 200 {
			t.Fatalf("close %+v = %d %s", req, rr.Code, rr.Body)
		}
		return env.Result.Closed
	}
	// ids alone stay inside the module's kinds.
	byIDs := modproto.MailCloseRequest{IDs: []string{r1.ID, other.ID}, Note: "done"}
	if n := closed(byIDs); n != 1 {
		t.Fatalf("close by ids closed %d; want 1", n)
	}
	if n := closed(byIDs); n != 0 {
		t.Fatalf("the repeated close closed %d; want 0", n)
	}
	byData := modproto.MailCloseRequest{Kinds: []string{"script.result"}, To: "user:customer",
		Data: map[string]string{"run": "r-1"}, Author: []string{"module:echo"}, CreatedBefore: "2030-01-01T00:00:00Z", Note: "run-done"}
	if n := closed(byData); n != 1 {
		t.Fatalf("close by data closed %d; want 1", n)
	}
	if n := closed(byData); n != 0 {
		t.Fatalf("the repeated close closed %d; want 0", n)
	}
	for id, note := range map[string]string{r1.ID: "done", r2.ID: "run-done", other.ID: ""} {
		l, _, err := f.mail.Show("user:customer", id)
		if err != nil || l.CloseNote != note || l.Open() != (note == "") {
			t.Errorf("letter %s = %+v, %v; want close note %q", id, l, err, note)
		}
	}
}

// The route itself refuses an empty author and a zero created_before: the
// Sender here accepts anything, so a 400 can only come from the route.
func TestMailCloseRouteRefusesEmptyAuthorAndZeroBound(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Mail: &recorder{}, Log: quiet()})
	tok, _ := reg.Mint(kindsModule(modproto.PermMailClose))
	for name, req := range map[string]modproto.MailCloseRequest{
		"empty author":        {Kinds: []string{"script.result"}, Author: []string{""}, Note: "x"},
		"zero created_before": {Kinds: []string{"script.result"}, CreatedBefore: "0001-01-01T00:00:00Z", Note: "x"},
		"zero with an offset": {Kinds: []string{"script.result"}, CreatedBefore: "0001-01-01T01:00:00+01:00", Note: "x"},
	} {
		body, _ := json.Marshal(req)
		wantErr(t, name, call(a, "POST", "/api/module/v1/mail/close", tok, string(body)), 400, "invalid_argument")
	}
	body, _ := json.Marshal(modproto.MailCloseRequest{Kinds: []string{"script.result"}, Author: []string{"agent:alice"},
		CreatedBefore: "2026-12-09T00:00:00Z", Note: "x"})
	if rr := call(a, "POST", "/api/module/v1/mail/close", tok, string(body)); rr.Code != 200 {
		t.Fatalf("a valid close = %d %s", rr.Code, rr.Body)
	}
}

// A close names at most maxCloseIDs letters: more are refused with a message
// that names the limit, before any statement runs.
func TestMailCloseRouteBoundsTheIDs(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Mail: &recorder{}, Log: quiet()})
	tok, _ := reg.Mint(kindsModule(modproto.PermMailClose))
	ids := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("m-%d", i)
		}
		return out
	}
	body, _ := json.Marshal(modproto.MailCloseRequest{IDs: ids(1001), Note: "x"})
	rr := call(a, "POST", "/api/module/v1/mail/close", tok, string(body))
	wantErr(t, "1001 ids", rr, 400, "invalid_argument")
	if !strings.Contains(rr.Body.String(), "1000") {
		t.Fatalf("refusal %s does not name the limit", rr.Body)
	}
	body, _ = json.Marshal(modproto.MailCloseRequest{IDs: ids(1000), Note: "x"})
	if rr := call(a, "POST", "/api/module/v1/mail/close", tok, string(body)); rr.Code != 200 {
		t.Fatalf("a close of 1000 ids = %d %s", rr.Code, rr.Body)
	}
}

func TestMailLetters(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	id := kindsModule(modproto.PermMailRead)
	tok := f.token(t, id)
	noPerm := f.token(t, kindsModule(modproto.PermMailSend))
	legacy := f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Kind: "script.result", Body: "1",
		NeedsReply: true, IdempotencyKey: idempotencyKey(id, "script-run:42")})
	keyed := f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Kind: "script.notice", Body: "2",
		IdempotencyKey: idempotencyKey(id, "k1")})
	f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Kind: "task.question", Body: "3"})
	if _, err := f.mail.Close("user:customer", keyed.ID, "seen"); err != nil {
		t.Fatal(err)
	}
	get := func(token string, q url.Values) *httptest.ResponseRecorder {
		return call(f.api, "GET", "/api/module/v1/mail/letters?"+q.Encode(), token, "")
	}
	list := func(q url.Values) []string {
		t.Helper()
		rr := get(tok, q)
		var env struct {
			Result modproto.MailLettersResponse `json:"result"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || rr.Code != 200 {
			t.Fatalf("letters %v = %d %s", q, rr.Code, rr.Body)
		}
		ids := []string{}
		for _, l := range env.Result.Letters {
			ids = append(ids, l.ID)
		}
		return ids
	}
	both := "script.result,script.notice"
	wantErr(t, "letters without mail.read", get(noPerm, url.Values{"to": {"user:customer"}, "kinds": {both}}), 403, "forbidden")
	wantErr(t, "letters without to", get(tok, url.Values{"kinds": {both}}), 400, "invalid_argument")
	wantErr(t, "letters without kinds", get(tok, url.Values{"to": {"user:customer"}}), 400, "invalid_argument")
	rr := get(tok, url.Values{"to": {"user:customer"}, "kinds": {"script.result,task.question"}})
	wantErr(t, "letters of a foreign kind", rr, 403, "forbidden")
	if !strings.Contains(rr.Body.String(), "task.question") {
		t.Errorf("the refusal does not name the kind: %s", rr.Body)
	}
	wantErr(t, "bad state", get(tok, url.Values{"to": {"user:customer"}, "kinds": {both}, "state": {"closed"}}), 400, "invalid_argument")
	wantErr(t, "bad order", get(tok, url.Values{"to": {"user:customer"}, "kinds": {both}, "order": {"up"}}), 400, "invalid_argument")
	wantErr(t, "bad limit", get(tok, url.Values{"to": {"user:customer"}, "kinds": {both}, "limit": {"501"}}), 400, "bad_request")

	for name, c := range map[string]struct {
		q    url.Values
		want []string
	}{
		"open":       {url.Values{"to": {"user:customer"}, "kinds": {both}}, []string{legacy.ID}},
		"any":        {url.Values{"to": {"user:customer"}, "kinds": {both}, "state": {"any"}}, []string{legacy.ID, keyed.ID}},
		"newest":     {url.Values{"to": {"user:customer"}, "kinds": {both}, "state": {"any"}, "order": {"newest"}}, []string{keyed.ID, legacy.ID}},
		"limit":      {url.Values{"to": {"user:customer"}, "kinds": {both}, "state": {"any"}, "limit": {"1"}}, []string{legacy.ID}},
		"legacy key": {url.Values{"to": {"user:customer"}, "kinds": {both}, "idempotency_key": {"script-run:42"}}, []string{legacy.ID}},
		"own key":    {url.Values{"to": {"user:customer"}, "kinds": {both}, "state": {"any"}, "idempotency_key": {"k1"}}, []string{keyed.ID}},
		"other to":   {url.Values{"to": {"agent:alice"}, "kinds": {both}}, []string{}},
	} {
		if got := list(c.q); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ids = %v; want %v", name, got, c.want)
		}
	}
}

func TestMailRoutesUnavailableWithoutMail(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Log: quiet()})
	tok, _ := reg.Mint(kindsModule(modproto.PermMailClose, modproto.PermMailRead))
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/module/v1/mail/close"}, {"GET", "/api/module/v1/mail/letters?to=user:customer&kinds=script.result"},
	} {
		if rr := call(a, c.method, c.path, tok, `{}`); rr.Code != 503 || errCode(t, rr) != "unavailable" {
			t.Errorf("%s %s = %d %s", c.method, c.path, rr.Code, rr.Body)
		}
	}
}

// kindOwners is a KindOwner over a fixed table: task.question belongs to
// tasks, budget.warn to the core.
func kindOwners(kind string) (string, bool) {
	owner, ok := map[string]string{"task.question": "tasks", "budget.warn": "core"}[kind]
	return owner, ok
}

// TestMailSendRefusesAKindOfAnotherModule: a module may send a letter of a
// kind it declares, of a kind nobody declares, or without a kind; a kind
// another module or the core owns answers 403 and nothing is sent.
func TestMailSendRefusesAKindOfAnotherModule(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	rec := &recorder{}
	a := New(Config{Tokens: reg, Mail: rec, KindOwner: kindOwners, Log: quiet()})
	notes := modulehost.Identity{Name: "notes", Protocol: 2, Permissions: []string{modproto.PermMailSend}, Send: true}
	notesTok, _ := reg.Mint(notes)
	tasks := notes
	tasks.Name = "tasks"
	tasksTok, _ := reg.Mint(tasks)
	for kind, owner := range map[string]string{"task.question": "tasks", "budget.warn": "the core"} {
		body, _ := json.Marshal(modproto.MailSendRequest{To: "agent:alice", Text: "x", Kind: kind})
		rr := call(a, "POST", "/api/module/v1/mail/send", notesTok, string(body))
		wantErr(t, "notes sends "+kind, rr, 403, "forbidden")
		want := "module notes may not send letters of kind " + kind + ": it belongs to " + owner
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("notes sends %s: %s; want %q", kind, rr.Body, want)
		}
	}
	if len(rec.letters) != 0 {
		t.Fatalf("refused letters were sent: %v", rec.letters)
	}
	for _, c := range []struct{ tok, kind string }{{tasksTok, "task.question"}, {notesTok, "notes.memo"}, {notesTok, ""}} {
		body, _ := json.Marshal(modproto.MailSendRequest{To: "agent:alice", Text: "x", Kind: c.kind})
		if rr := call(a, "POST", "/api/module/v1/mail/send", c.tok, string(body)); rr.Code != 200 {
			t.Errorf("send of kind %q = %d %s; want 200", c.kind, rr.Code, rr.Body)
		}
	}
	if len(rec.letters) != 3 {
		t.Fatalf("accepted letters = %v; want 3", rec.letters)
	}
}
