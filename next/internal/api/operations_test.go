package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestOperationRPC(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	store := r.Operations
	m := op.NewManager(store)
	defer m.Shutdown(context.Background())
	a, err := NewWithLogger(r, Identity{}, nil, slog.Default(), m)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(logkit.WithIDs(t.Context(), "req99", 0), 5*time.Second)
	defer cancel()
	var started operationID
	for _, req := range []string{
		`{"method":"core.agent.start","params":{"name":"bob"}}`,
		`{"method":"core.image.build","params":{"name":"basic","source":"relative"}}`,
		`{"method":"core.image.build","params":{"name":"basic","source":"/","extra":true}}`,
	} {
		var rpc *rpckit.Error
		if err := a.Registry.Call(ctx, "daemon.operation.start", json.RawMessage(req), &started); !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("%s: %v", req, err)
		}
	}
	if rows, err := store.List(ctx, 0, 10); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	for method, params := range map[string]any{
		"list":    page{Before: -1},
		"logs":    eventPage{ID: 1, Limit: -1},
		"cleanup": retention{OlderThan: "0d"},
		"preview": preview{Path: "relative"},
	} {
		err := a.Registry.Call(ctx, "daemon.operation."+method, params, nil)
		if rpc, ok := errors.AsType[*rpckit.Error](err); !ok || rpc.Code != -32602 {
			t.Errorf("%s accepted invalid parameters or returned the wrong error: %v", method, err)
		}
	}
	ch, stop := m.Subscribe()
	defer stop()
	request := map[string]any{"method": "core.image.build", "params": map[string]string{"source": t.TempDir(), "name": "basic"}}
	if err := a.Registry.Call(ctx, "daemon.operation.start", request, &started); err != nil {
		t.Fatal(err)
	}
	id := map[string]int64{"id": started.ID}
	var status op.Operation
	for {
		if err := a.Registry.Call(ctx, "daemon.operation.inspect", id, &status); err != nil {
			t.Fatal(err)
		}
		if !status.Finished.IsZero() {
			break
		}
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if status.Status != "failed" || status.RequestID != "req99" || !strings.Contains(string(status.Diagnostic), "image.manifest_not_found") {
		t.Fatalf("%+v %s", status, status.Diagnostic)
	}
	var logs []op.Event
	if err := a.Registry.Call(ctx, "daemon.operation.logs", id, &logs); err != nil || len(logs) == 0 || logs[len(logs)-1].Seq != status.Seq {
		t.Fatal(logs, err)
	}
	if err := a.Registry.Call(ctx, "daemon.operation.cleanup", retention{DryRun: true, OlderThan: "7d"}, nil); err != nil {
		t.Fatal(err)
	}
	var rows []op.Operation
	if err := a.Registry.Call(ctx, "daemon.operation.list", page{Limit: 1}, &rows); err != nil || len(rows) != 1 || rows[0].ID != started.ID {
		t.Fatal(rows, err)
	}
}

func TestOperationApproval(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	manager := op.NewManager(r.Operations)
	defer manager.Shutdown(context.Background())
	a, err := NewWithLogger(r, Identity{}, nil, slog.Default(), manager)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "run")
	if err := os.WriteFile(program, []byte("original"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(`{"name":"sample","version":"1","protocol":1,"binary":"run","permissions":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var approved approval
	if err := a.Registry.Call(t.Context(), "daemon.operation.preview", preview{dir}, &approved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("replacement"), 0700); err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(install{dir, &approved.Permissions})
	var rpc *rpckit.Error
	err = a.Registry.Call(t.Context(), "daemon.operation.start", startOperation{"core.module.install", params, approved.Digest}, nil)
	if !errors.As(err, &rpc) || !strings.Contains(string(rpc.Data), "module.package_changed") {
		t.Fatal(err)
	}
	if rows, err := r.Operations.List(t.Context(), 0, 1); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestRedactInstallation(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	manager := op.NewManager(r.Operations)
	defer manager.Shutdown(context.Background())
	a, err := NewWithLogger(r, Identity{}, nil, slog.Default(), manager)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run"), []byte("original"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(`{"name":"sk-abcdefghijklm","version":"sk-abcdefghijklm","protocol":1,"binary":"run","permissions":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var approved approval
	if err := a.Registry.Call(t.Context(), "daemon.operation.preview", preview{dir}, &approved); err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(install{dir, &approved.Permissions})
	var started operationID
	if err := a.Registry.Call(t.Context(), "daemon.operation.start", startOperation{"core.module.install", params, approved.Digest}, &started); err != nil {
		t.Fatal(err)
	}
	updates, stop := manager.Subscribe()
	defer stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		row, err := r.Operations.Get(ctx, started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !row.Finished.IsZero() {
			if row.Status != "succeeded" || strings.Contains(string(row.Result), "abcdefghijklm") {
				t.Fatal(row.Status, string(row.Result))
			}
			break
		}
		select {
		case <-updates:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestDetachedRegistryOperations(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private-registry-response", http.StatusForbidden)
	}))
	defer server.Close()
	ref := strings.TrimPrefix(server.URL, "http://") + "/team/demo:test"
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	manager := op.NewManager(r.Operations)
	defer manager.Shutdown(context.Background())
	a, err := NewWithLogger(r, Identity{}, nil, slog.Default(), manager)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Images.Build(dir, "demo", nil); err != nil {
		t.Fatal(err)
	}
	updates, stop := manager.Subscribe()
	defer stop()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for method, params := range map[string]any{"core.image.push": push{"demo", ref}, "core.image.pull": reference{ref}} {
		request := map[string]any{"method": method, "params": params}
		var started operationID
		submit, disconnect := context.WithCancel(ctx)
		err := a.Registry.Call(submit, "daemon.operation.start", request, &started)
		disconnect()
		if err != nil {
			t.Fatal(err)
		}
		for {
			row, err := r.Operations.Get(ctx, started.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !row.Finished.IsZero() {
				var events []op.Event
				if err := a.Registry.Call(ctx, "daemon.operation.logs", map[string]int64{"id": started.ID}, &events); err != nil {
					t.Fatal(err)
				}
				logs, _ := json.Marshal(events)
				if row.Status != "failed" || row.Kind != method || !strings.Contains(string(row.Diagnostic), "image.registry_denied") || len(events) < 3 || strings.Contains(string(row.Diagnostic)+string(logs), "private-registry-response") {
					t.Fatal(row, string(logs))
				}
				break
			}
			select {
			case <-updates:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
}

func TestPublicImageRedactsOperationHistory(t *testing.T) {
	const secret = "sk-abcdefghijklm"
	got := publicImage(core.Image{Name: secret, Tags: []string{"latest", secret}, Capabilities: []string{secret}, Skills: []string{secret}})
	b, err := json.Marshal(got)
	if err != nil || strings.Contains(string(b), "abcdefghijklm") || got.Tags[0] != "latest" {
		t.Fatalf("unsafe or incomplete image summary: %s %v", b, err)
	}
}

func TestLibraryPullGuard(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	server := httptest.NewServer(registry.New())
	defer server.Close()
	repo := server.Listener.Addr().String() + "/team/demo"
	ref := repo + ":test"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	manager := op.NewManager(r.Operations)
	defer manager.Shutdown(context.Background())
	a, err := NewWithLogger(r, Identity{}, nil, slog.Default(), manager)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	build := func(name, body string) core.Image {
		if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
		img, err := r.Images.Build(dir, name, []string{"test"})
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	remote := build("demo", "")
	if _, err := r.Images.Push(ctx, "demo:test", ref); err != nil {
		t.Fatal(err)
	}
	local := build(repo, "capabilities:\n  - name: mail\n")
	params := map[string]string{"ref": ref, "replace_digest": ""}
	if err := a.Registry.Call(ctx, "core.image.pull", params, nil); err == nil || !strings.Contains(err.Error(), "tag already exists or changed") {
		t.Error(err)
	}
	updates, stop := manager.Subscribe()
	defer stop()
	var started operationID
	params["replace_digest"] = remote.Digest
	if err := a.Registry.Call(ctx, "daemon.operation.start", map[string]any{"method": "core.image.pull", "params": params}, &started); err != nil {
		t.Fatal(err)
	}
	for {
		row, err := r.Operations.Get(ctx, started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !row.Finished.IsZero() {
			if row.Status != "failed" || !strings.Contains(string(row.Diagnostic), "image.tag_changed") {
				t.Fatal(row, string(row.Diagnostic))
			}
			break
		}
		select {
		case <-updates:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if got, err := r.Images.Inspect(ref); err != nil || got.Digest != local.Digest {
		t.Fatal(got, err)
	}
	params["replace_digest"] = local.Digest
	var got core.Image
	if err := a.Registry.Call(ctx, "core.image.pull", params, &got); err != nil || got.Digest != remote.Digest {
		t.Fatal(got, err)
	}
}
