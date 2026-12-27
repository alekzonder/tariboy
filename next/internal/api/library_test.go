package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestLibraryOperator(t *testing.T) {
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	denied := WithActivity(ctx, func(bool) bool { return false })
	ref := core.ResourceRef{SourceID: "my", Kind: "skill", Path: "private", Revision: "bad"}
	for method, in := range map[string]any{
		"library.list": struct{}{}, "library.inspect": ref,
		"library.source.add":       core.SourceInput{Name: "test", Kind: "dir", Address: "/tmp"},
		"library.source.refresh":   core.SourceID{SourceID: "my"},
		"library.source.remove":    core.SourceID{SourceID: "my", Confirmed: true},
		"library.save":             core.ResourceDraft{SourceID: "my", Kind: "skill", Name: "test", Files: []core.ResourceFile{}},
		"library.copy":             core.CopyRequest{Ref: ref, TargetID: "my"},
		"library.commit":           core.CommitRequest{Ref: ref, Message: "demo", Paths: []string{}, ExpectedRevision: "test"},
		"library.push":             core.PushRequest{SourceID: "my", Branch: "main", Commit: "test", ExpectedHead: "old"},
		"library.image.fromThread": map[string]any{"id": "id", "name": "demo", "resources": []core.ResourceRef{}},
		"thread.environment":       core.ThreadID{ID: "id"},
		"thread.configure":         map[string]any{"id": "id", "environment": core.EnvironmentChange{}},
	} {
		var rpc *rpckit.Error
		if err := a.Registry.Call(denied, "core."+method, in, nil); !errors.As(err, &rpc) || rpc.Code != -32001 {
			t.Errorf("%s: %v", method, err)
		}
	}
	var th core.Thread
	if err := a.Registry.Call(ctx, "core.thread.create", map[string]string{"harness": "stub", "execution_mode": "exec", "cwd": t.TempDir(), "permission_mode": "default"}, &th); err != nil {
		t.Fatal(err)
	}
	var env core.ThreadEnvironment
	if err := a.Registry.Call(ctx, "core.thread.environment", core.ThreadID{ID: th.ID}, &env); err != nil || env.Revision != "" {
		t.Fatal(env, err)
	}
	if err := a.Registry.Call(ctx, "core.thread.configure", map[string]any{"id": th.ID, "environment": core.EnvironmentChange{}}, &env); err != nil || env.Revision == "" {
		t.Fatal(env, err)
	}
	if err := a.Registry.Call(ctx, "core.library.inspect", ref, nil); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	if err := a.Registry.Call(ctx, "core.image.build", map[string]any{"source": t.TempDir(), "library_ref": ref, "name": "demo", "tags": []string{"test"}}, nil); err == nil {
		t.Fatal("ambiguous build")
	}
}

func TestLibraryOperatorOnly(t *testing.T) {
	methods, err := core.PeerMethods()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range methods {
		if strings.HasPrefix(m.Name, "core.library.") || m.Name == "core.thread.configure" || m.Name == "core.thread.environment" || strings.Contains(string(m.Params), `"environment"`) {
			t.Fatal(m.Name)
		}
	}
}

func TestLibraryDiagnostics(t *testing.T) {
	for _, msg := range []string{"approve this MCP revision before connecting", "resource unavailable or revision changed", "read-only source", "resource conflicts with a native skill", "thread environment revision changed", "selected resource is no longer connected"} {
		if got := fallback("core.thread.configure", errors.New(msg)); got.Message != msg {
			t.Error(got)
		}
		if got := fallback("core.thread.configure", errors.New(msg+": /private/token")); got.Code != "internal_error" {
			t.Error(got)
		}
	}
}
