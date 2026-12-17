package daemon

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/audit"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type redeliveryAuditSocket struct {
	core                *coreParts
	socket, token, path string
	stop                context.CancelFunc
}

func newRedeliveryAuditSocket(t *testing.T) redeliveryAuditSocket {
	t.Helper()
	o := phaseOptions(t)
	o.Modules, o.runtimeDir = "off", testutil.ShortDir(t)
	proc, c, _ := phaseCore(t, o)
	if err := c.agents.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	pl := buildModuleHost(proc, c)
	t.Cleanup(pl.host.StopAll)
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "tasks", Version: "1", ProtocolVersion: 2, Permissions: []string{"audit.redelivery", modproto.PermAgentsRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.host.StopEmbedded(env.Name) })
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	a := newModuleAPI(ctx, c, pl, &moduleParts{gateway: &gateway.Gateway{}}, nil, nil, nil, nil, nil, nil, proc.log)
	p, err := startPrivateAPI(o.runtimeDir, a, make(chan error, 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.stop(); err != nil {
			t.Error(err)
		}
	})
	return redeliveryAuditSocket{
		core: c, socket: p.listener.Addr().String(), token: env.Token,
		path: agentdir.New(proc.paths.AgentsDir(), "alice").AuditLog(), stop: stop,
	}
}

func TestRedeliveryAuditLongCooldownOnPrivateSocket(t *testing.T) {
	t.Parallel()
	if strconv.IntSize < 64 {
		t.Skip("requires a 64-bit cooldown")
	}
	f := newRedeliveryAuditSocket(t)
	hints, unsubscribe := f.core.hub.Subscribe("alice", nil)
	defer unsubscribe()
	pause := int64(10_000_000_000)
	req := modproto.RedeliveryAuditRequest{
		IterationID: "импорт 1", Subject: "T-1", Failures: 3, PauseS: int(pause), LastStatus: "timeout",
	}
	if err := modkit.NewClient(f.socket, f.token).AuditRedelivery(t.Context(), "alice", req); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-hints:
		t.Fatalf("unexpected operator event: %+v", e)
	default:
	}
	log, err := os.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	dec := json.NewDecoder(log)
	dec.UseNumber()
	var got audit.Event
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"task_key": "T-1", "failures": json.Number("3"), "pause_s": json.Number("10000000000"), "last_status": "timeout"}
	if got.Seq != 1 || got.Type != "goal_redelivered" || got.Source != "system" || got.IterationID != req.IterationID || !maps.Equal(got.Data, want) {
		t.Fatalf("redelivery event: %+v", got)
	}
	if err := dec.Decode(&got); err != io.EOF {
		t.Fatalf("expected a single audit entry, got another record or error: %+v, %v", got, err)
	}
}

func TestRedeliveryAuditOnPrivateSocket(t *testing.T) {
	t.Parallel()
	f := newRedeliveryAuditSocket(t)
	c, socket, path := f.core, f.socket, f.path
	client := unixClient(socket)
	defer client.CloseIdleConnections()
	client.Timeout = 3 * time.Second
	post := func(want int) {
		t.Helper()
		const body = `{"iteration_id":"импорт 1","subject":"T-1","failures":3,"pause_s":901,"last_status":"timeout"}`
		req, err := http.NewRequestWithContext(t.Context(), "POST", "http://unix"+modproto.APIPrefix+"agents/alice/audit/redelivery", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want || (want == 200 && strings.TrimSpace(string(data)) != `{"ok":true,"result":{"attempted":true}}`) {
			t.Fatalf("audit: status %d, body %s, err %v, want %d", res.StatusCode, data, err, want)
		}
	}
	c.rec.Record("alice", "before", "{}")
	hints, unsubscribe := c.hub.Subscribe("alice", nil)
	defer unsubscribe()
	post(200)
	select {
	case e := <-hints:
		t.Fatalf("unexpected operator event: %+v", e)
	default:
	}
	c.rec.Record("alice", "after", "{}")
	rows, err := audit.ReadEvents(path, 0, 0)
	if err != nil || len(rows) != 3 {
		t.Fatalf("alice audit = %+v, %v", rows, err)
	}
	if rows[0].Seq != 1 || rows[0].Type != "before" || rows[2].Seq != 3 || rows[2].Type != "after" {
		t.Fatalf("core sequence: %+v", rows)
	}
	want := map[string]any{"task_key": "T-1", "failures": float64(3), "pause_s": float64(901), "last_status": "timeout"}
	if got := rows[1]; got.Seq != 2 || got.Type != "goal_redelivered" || got.Source != "system" || got.IterationID != "импорт 1" || !maps.Equal(got.Data, want) {
		t.Fatalf("redelivery event: %+v", got)
	}

	// A directory blocks appends even when the test runs with elevated privileges.
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	post(200)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.stop()
	post(503)
	checkModuleResponse(t, socket, f.token, modproto.APIPrefix+"agents", 200)
	if got := c.audit.For("alice").Record("final", "system", "", nil); got != 4 {
		t.Fatalf("sequence after failed and stopped attempts: %d", got)
	}
}
