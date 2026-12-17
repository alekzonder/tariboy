package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func TestUIRegistration(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m := testManifest("reports")
	c := &m.API.Commands[0]
	c.Schemas = nil
	c.Args = append(c.Args, protocol.Arg{Name: "agent", Type: protocol.ArgString, Required: true})
	*c = modkit.WithResult[protocol.UIResult](modkit.Command{Command: *c}).Command
	m.Permissions = []string{protocol.PermUIDisplay}
	m.UI = modkit.NewUI(protocol.UIScreen{ID: "view", Title: "View", Slot: protocol.UISlotAgent,
		Actions: []protocol.UIAction{{ID: "run", Label: "Run", Command: c.Path,
			Fields: []protocol.UIField{{Name: "name", Label: "Name", Required: true}}}}})
	raw, err := json.Marshal(m)
	must(t, err)
	m.API = protocol.API{}
	must(t, json.Unmarshal(raw, &m))
	g := hs.gw
	hs.activate(t, m)
	if len(g.UICatalog()) != 0 {
		t.Fatal("unapproved UI")
	}
	live := true
	m.State.UIActive = func() bool { return live }
	mod := hs.activate(t, m)
	if _, err := m.DecodeUI(); err != nil {
		t.Fatal(err)
	}
	cat := g.UICatalog()
	if len(cat) != 1 || cat[0].Module != m.Name || cat[0].Revision == "" || cat[0].UI.Version != 1 {
		t.Fatal(cat)
	}
	req := modulemanifest.UIRequest{Module: m.Name, Revision: cat[0].Revision, Screen: "view", Action: "run", Agent: "alice", Fields: map[string]string{"name": "book"}}
	reject := func(q modulemanifest.UIRequest) {
		t.Helper()
		if out, err := g.CallUI(t.Context(), q); err == nil || out.Message != "" || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid result %+v %v", out, err)
		}
	}
	for _, change := range []func(*modulemanifest.UIRequest){
		func(q *modulemanifest.UIRequest) { q.Agent = "" },
		func(q *modulemanifest.UIRequest) { q.Module = "other" },
		func(q *modulemanifest.UIRequest) { q.Action = c.Path },
		func(q *modulemanifest.UIRequest) { q.Screen = "other" },
		func(q *modulemanifest.UIRequest) { q.Fields = nil },
		func(q *modulemanifest.UIRequest) { q.Fields = map[string]string{"name": "book", "agent": "bob"} },
		func(q *modulemanifest.UIRequest) { q.Fields = map[string]string{"name": "\n"} },
	} {
		q := req
		change(&q)
		reject(q)
	}
	if len(mod.Calls()) != 0 {
		t.Fatal(mod.Calls())
	}
	const valid = `{"ok":true,"result":{"message":"done"}}`
	reply := valid
	mod.answer = func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, reply) }
	out, err := g.CallUI(t.Context(), req)
	if err != nil || out.Message != "done" {
		t.Fatal(out, err)
	}
	if calls := mod.Calls(); len(calls) != 1 || calls[0].Path != "/commands/reports.ls" || calls[0].Body != `{"params":{"agent":"alice","name":"book"}}` {
		t.Fatal(calls)
	}
	for _, reply = range []string{`{"ok":false,"error":"private"}`, `{"ok":true,"result":{"message":"private","extra":1}}`, valid + strings.Repeat(" ", 1<<17)} {
		reject(req)
	}
	mod.answer = func(w http.ResponseWriter, r *http.Request) { g.Deactivate(m.Name); _, _ = io.WriteString(w, valid) }
	reject(req)
	if len(mod.Calls()) != 5 {
		t.Fatal("unexpected replay")
	}
	mod = hs.activate(t, m)
	reject(req)
	req.Revision = g.UICatalog()[0].Revision
	var attempts atomic.Int32
	sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, valid)
	}))
	g.backend = NewSocketBackend(func(string) (string, bool) { return sock, true })
	reject(req)
	if attempts.Load() != 1 {
		t.Fatal("unexpected attempts", attempts.Load())
	}
	g.backend = NewHandlerBackend(func(string) (http.Handler, bool) { live = false; return mod, true })
	reject(req)
	if len(mod.Calls()) != 0 || len(g.UICatalog()) != 0 {
		t.Fatal("dispatched after withdrawal")
	}
	m.UI = []byte(`{"version":2}`)
	live = true
	hs.activate(t, m)
	if len(g.UICatalog()) != 0 {
		t.Fatal("unsupported UI")
	}
}
