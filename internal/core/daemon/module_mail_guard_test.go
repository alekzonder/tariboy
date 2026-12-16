package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Give the isolated guard matrix a trusted Goal sender without a worker
// racing its sends. The real child's reference privileges are checked at launch.
func startMailGuard(t *testing.T, off bool) (*coreParts, *managerParts, *modkit.Client, *modulehost.Host) {
	t.Helper()
	p := paths.New(t.TempDir())
	p.Runtime = testutil.ShortDir(t)
	t.Setenv("TARIBOY_BASE_DIR", p.Base)
	t.Setenv("TARIBOY_RUNTIME_DIR", p.RuntimeDir())
	t.Setenv("TARIBOY_HTTP_ADDR", "127.0.0.1:0")
	if err := p.EnsureBase(); err != nil {
		t.Fatal(err)
	}
	storetest.Seed(t, p.DB())
	ctx := t.Context()
	var stack shutdownStack

	proc := &process{paths: p, log: slog.Default(), modulesOff: off}
	t.Cleanup(func() { stack.run(proc.log, nil) })
	c, err := openStore(ctx, proc, &stack)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := buildTasks(proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(ctx, Options{}, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	stack.push("ai-limit-events", px.limitEvents.Close)
	pl := buildModuleHost(proc, c)
	mg := buildManager(ctx, Options{}, proc, c, tk, px, pl)
	stack.push("operations", mg.cctx.Operations.Shutdown)
	stack.push("module operations", pl.modules.api.StopOperations)
	private, err := startPrivateAPI(p.RuntimeDir(), pl.modules.api, make(chan error, 1))
	if err != nil {
		t.Fatal(err)
	}
	stack.push("module-api", func() {
		if err := private.stop(); err != nil {
			t.Error(err)
		}
	})
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "guard", Version: "1", ProtocolVersion: 2,
		Permissions: []string{modproto.PermMailSend, modproto.PermMailClose, modproto.PermAgentsRead, modproto.PermAgentsFields},
		AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey},
		Mail:        modulehost.MailCaps{Senders: []string{"system:goal"}, Kinds: []modproto.MailKind{{Kind: "task.goal"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stack.push("goal-sender", func() { pl.host.StopEmbedded(env.Name) })
	startRuntime(ctx, proc, mg, pl, &stack)
	if id, ok := pl.tokens.Resolve(env.Token); !ok || !id.RequiresAgentIncarnation() || id.CanReferenceAgents() {
		t.Fatal("expected a trusted sender without reference privileges")
	}
	return c, mg, modkit.NewClient(private.listener.Addr().String(), env.Token), pl.host
}

// This provider sorts after the trusted sender. Pause in the real hook dispatch, which
// must leave both the marker mutex and the database writer free for mail.
func mailGuardHooks(t *testing.T, host *modulehost.Host) (<-chan string, chan<- bool) {
	t.Helper()
	env, err := host.AddEmbedded(modulehost.Manifest{Name: "watch", Version: "1.0", ProtocolVersion: modproto.ProtocolV2,
		Hooks: []string{modproto.HookAgentRemoveCheck, modproto.HookAgentExport, modproto.HookAgentImport}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(env.Name) })
	ln, err := net.Listen("unix", env.Socket)
	if err != nil {
		t.Fatal(err)
	}
	entered, answer := make(chan string), make(chan bool, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hook := strings.TrimPrefix(r.URL.Path, "/hooks/")
		if hook == modproto.HookAgentExport {
			api.WriteOK(w, modproto.ExportResponse{Data: json.RawMessage(`{}`)})
			return
		}
		select {
		case entered <- hook:
		case <-r.Context().Done():
			return
		}
		select {
		case allow := <-answer:
			api.WriteOK(w, modproto.AgentRemoveCheckResponse{Allow: allow, Message: "refused"})
		case <-r.Context().Done():
		}
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	if err := host.ServeEmbedded(env.Name); err != nil {
		t.Fatal(err)
	}
	return entered, answer
}

func TestModuleMailGuardLifecycle(t *testing.T) {
	// Sequential because the daemon phases use the process environment.
	t.Run("standard", func(t *testing.T) { checkMailGuard(t, false) })
	t.Run("off", func(t *testing.T) { checkMailGuard(t, true) })
}

func TestModuleMailGuardFullReferencesTakePrecedence(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	if err := as.Create(agent.Agent{Name: "dev", ImageRef: "img:1"}); err != nil {
		t.Fatal(err)
	}
	refs := store.NewAgentReferences(st)
	manager := loop.NewManager(loop.ManagerConfig{
		Store: as, AgentsDir: t.TempDir(), RuntimeDir: testutil.ShortDir(t), References: refs,
		BeginRemoval: func(context.Context, string) (func(), error) {
			return nil, errors.New("second marker acquisition")
		},
		RemoveCheck: func(_ context.Context, name, _ string) (modproto.AgentRemoveCheckResponse, error) {
			if !refs.Removing(name) {
				return modproto.AgentRemoveCheckResponse{}, errors.New("missing full marker")
			}
			return modproto.AgentRemoveCheckResponse{Allow: true}, nil
		},
	})
	defer manager.Shutdown()
	if err := manager.Remove("dev", true, store.RemoveModeRemove); err != nil || refs.Removing("dev") {
		t.Fatalf("remove: %v, marked: %t", err, refs.Removing("dev"))
	}
}

func checkMailGuard(t *testing.T, off bool) {
	c, mg, client, host := startMailGuard(t, off)
	entered, answer := mailGuardHooks(t, host)
	dir := filepath.Join(mg.cctx.BaseDir, "agents")
	for _, name := range []string{"dev", "source"} {
		if err := c.agents.Create(agent.Agent{Name: name, ImageRef: "img:1", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(t.TempDir(), "source.tar.gz")
	backup, _ := mg.reg.Get("backup")
	if _, err := registry.Call(mg.cctx, t.Context(), backup, map[string]any{"target": "source", "output": archive}); err != nil {
		t.Fatal(err)
	}
	restore, _ := mg.reg.Get("restore")
	replace := func(ctx context.Context, force bool) error {
		_, err := registry.Call(mg.cctx, ctx, restore, map[string]any{"file": archive, "name": "dev", "force": force})
		return err
	}
	goal := func(name string) modproto.MailSendRequest {
		t.Helper()
		a, err := c.agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		return modproto.MailSendRequest{From: "system:goal", To: "agent:" + name, Kind: "task.goal", Subject: "Goal T-1", Text: "wake",
			IfGoal: &modproto.GoalMailCondition{Incarnation: a.ModuleView().Incarnation, GoalConfigRevision: a.GoalConfigRevision}}
	}
	unguarded := goal("dev")
	unguarded.IfGoal = nil
	var ce *modkit.CoreError
	if _, err := client.SendMail(t.Context(), unguarded); !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "bad_request" {
		t.Errorf("trusted Goal without condition: %v", err)
	}
	send := func(name string) {
		t.Helper()
		resp, err := client.SendMail(t.Context(), goal(name))
		if err != nil || len(resp.Letters) != 1 {
			t.Errorf("send to %s: %v, %v", name, resp, err)
		}
	}
	checkConflict := func(err error, code string) {
		t.Helper()
		var ce *modkit.CoreError
		if !errors.As(err, &ce) || ce.Status != 409 || ce.Code != code {
			t.Errorf("want 409 %s, got %v", code, err)
		}
	}
	paused := func(hook string, run func() error, allow bool) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		select {
		case got := <-entered:
			if got != hook {
				t.Fatalf("got hook %s, want %s", got, hook)
			}
		case err := <-done:
			t.Fatalf("missed hook %s: %v", hook, err)
		case <-time.After(5 * time.Second):
			t.Fatalf("blocked before %s", hook)
		}
		probe, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		if err := c.st.DB.PingContext(probe); err != nil {
			t.Fatalf("writer unavailable during %s: %v", hook, err)
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := replace(cancelled, false); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Errorf("cancelled restore: %v", err)
		}
		// The canceled waiter must not release the active operation's marker.
		_, err := client.SendMail(t.Context(), goal("dev"))
		checkConflict(err, modproto.CodeAgentRemoving)
		_, err = client.CloseMail(t.Context(), modproto.MailCloseRequest{To: "agent:dev", Kinds: []string{"task.goal"}, Note: "iteration-end:i",
			IfRecipient: &modproto.RecipientCondition{SourceSeq: 1}})
		checkConflict(err, modproto.CodeAgentRemoving)
		send("source")
		answer <- allow
		err = <-done
		if mg.cctx.AgentReferences.Removing("dev") {
			t.Fatalf("marker leaked after %s", hook)
		}
		return err
	}
	remove := func() error { return mg.manager.Remove("dev", true, store.RemoveModePurge) }
	if err := paused(modproto.HookAgentRemoveCheck, remove, false); err == nil || err.Error() != "refused" {
		t.Fatalf("refusal: %v", err)
	}
	send("dev")
	old := goal("dev")
	if _, err := c.st.DB.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON agents BEGIN SELECT RAISE(ABORT,'rollback test'); END`); err != nil {
		t.Fatal(err)
	}
	if err := replace(t.Context(), true); err == nil || !strings.Contains(err.Error(), "rollback test") {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := c.st.DB.Exec("DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if goal("dev").IfGoal.Incarnation != old.IfGoal.Incarnation {
		t.Fatal("rollback replaced agent")
	}
	send("dev")
	if err := paused(modproto.HookAgentRemoveCheck, remove, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.agents.Get("dev"); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("after purge: %v", err)
	}

	// A file at the destination prevents unpack only after the row commits.
	path := filepath.Join(dir, "dev")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replace(t.Context(), true); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("unpack: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	send("dev")
	before := goal("dev")
	if err := paused(modproto.HookAgentImport, func() error { return replace(t.Context(), true) }, true); err != nil {
		t.Fatal(err)
	}
	_, err := client.SendMail(t.Context(), before)
	checkConflict(err, modproto.CodeGoalConflict)
	send("dev")
}
