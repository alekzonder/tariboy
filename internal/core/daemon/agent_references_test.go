package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Only the fixture connects the module API, manager and restore. Both socket
// calls must make progress while the same name is marked.
func TestAgentReferenceHost(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	as := agent.NewStore(s)
	base, run := t.TempDir(), testutil.ShortDir(t)
	dir := filepath.Join(base, "agents")
	var pairs []modproto.AgentReference
	for _, name := range []string{"dev", "other"} {
		if err := as.Create(agent.Agent{Name: name, ImageRef: "img:1"}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		ag, err := as.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, modproto.AgentReference{Name: name, Incarnation: ag.ModuleView().Incarnation})
	}
	var archive bytes.Buffer
	if _, err := backup.Build(&archive, s, dir, "dev", backup.Options{}, time.Now); err != nil {
		t.Fatal(err)
	}
	refs := store.NewAgentReferences(s)
	tokens := modulehost.NewTokenRegistry(nil)
	host := modulehost.NewHost(modulehost.HostConfig{Store: modulehost.NewStore(s, nil), Tokens: tokens,
		ModulesDir: filepath.Join(base, "modules"), EmbeddedSocketDir: filepath.Join(run, "module-sockets"), ModulesOff: true})
	defer host.StopAll()
	env, err := host.AddEmbedded(modulehost.Manifest{Name: "owner", Version: "1.0", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermAgentsReferences}, Hooks: []string{modproto.HookAgentRemoveCheck}})
	if err != nil {
		t.Fatal(err)
	}
	defer host.StopEmbedded(env.Name)
	core := moduleapi.New(moduleapi.Config{Log: slog.Default(), Tokens: tokens, References: refs})
	defer core.StopOperations()
	client := moduleapitest.Serve(t, core, env.Token)
	hold := modproto.AgentReferencePatch{Version: "0", Hold: pairs[:1]}
	held, err := client.PatchAgentReferences(t.Context(), hold)
	if err != nil {
		t.Fatal(err)
	}
	restore := func(ctx context.Context) error {
		_, err := backup.Restore(bytes.NewReader(archive.Bytes()), s, dir, backup.RestoreOptions{Force: true, References: refs, Context: ctx})
		return err
	}
	if err := restore(t.Context()); err == nil {
		t.Fatal("restored a referenced agent")
	}

	ln, err := net.Listen("unix", env.Socket)
	if err != nil {
		t.Fatal(err)
	}
	entered, answer := make(chan struct{}), make(chan bool, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		case <-r.Context().Done():
			return
		}
		select {
		case allow := <-answer:
			api.WriteOK(w, modproto.AgentRemoveCheckResponse{Allow: allow, Message: "pool member"})
		case <-r.Context().Done():
		}
	})}
	go func() { _ = server.Serve(ln) }()
	defer server.Close()
	if err := host.ServeEmbedded(env.Name); err != nil {
		t.Fatal(err)
	}
	manager := loop.NewManager(loop.ManagerConfig{Store: as, Log: slog.Default(), AgentsDir: dir, RuntimeDir: run, References: refs, RemoveCheck: host.CheckGuardedAgentRemoval})
	defer manager.Shutdown()
	done := make(chan error, 1)
	begin := func() {
		go func() { done <- manager.Remove("dev", true, store.RemoveModeRemove) }()
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("hook not reached: %v", err)
		}
	}
	begin()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := restore(cancelled); !errors.Is(err, context.Canceled) || !refs.Removing("dev") {
		t.Fatalf("concurrent restore: %v", err)
	}
	hold.Version = held.Version
	requireConflict := func(code string) {
		t.Helper()
		_, err := client.PatchAgentReferences(t.Context(), hold)
		var ce *modkit.CoreError
		if !errors.As(err, &ce) || ce.Status != 409 || ce.Code != code {
			t.Fatalf("want 409 %s, got %v", code, err)
		}
	}
	requireConflict(modproto.CodeAgentRemoving)
	answer <- false
	if err := <-done; err == nil || err.Error() != "pool member" || refs.Removing("dev") {
		t.Fatalf("hook refusal: %v", err)
	}
	begin()
	answer <- true
	if err := <-done; err == nil || err.Error() != "agent dev is referenced by module owner" || refs.Removing("dev") {
		t.Fatalf("durable refusal: %v", err)
	}
	begin()
	released, err := client.PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: held.Version, Release: pairs[:1]})
	if err != nil {
		t.Fatal(err)
	}
	other, err := client.PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: released.Version, Hold: pairs[1:]})
	if err != nil {
		t.Fatal(err)
	}
	answer <- true
	if err := <-done; err != nil || refs.Removing("dev") {
		t.Fatalf("remove after release: %v", err)
	}
	if err := restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	hold.Version = other.Version
	requireConflict(modproto.CodeAgentChanged)
}
