package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/internal/testutil/storefixture"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func storeCallbackClient(t *testing.T, loseReply bool) (*image.Store, *managerParts, *modkit.Client) {
	t.Helper()
	images, mg, pl := moduleImageAPI(t)
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "stores", Version: "1", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermStoresCallbacks},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.host.StopEmbedded(env.Name) })
	private := pl.modules.api.PrivateHandler()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		private.ServeHTTP(w, r)
		if loseReply {
			// Abort before net/http flushes the buffered acknowledgement.
			panic(http.ErrAbortHandler)
		}
	})
	return images, mg, moduleapitest.Serve(t, handler, env.Token)
}

func checkStoreCallbackError(t *testing.T, err error, status int, code, message string) {
	t.Helper()
	var se *modproto.ServiceError
	if !errors.As(err, &se) || se.Status != status || se.Code != code || !strings.Contains(se.Msg, message) {
		t.Fatalf("callback error = %#v, want %d %s containing %q", err, status, code, message)
	}
}

func callbackImageSource(t *testing.T, dir, fields string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 2\n"+fields), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStoreCallbackAgentImageBuild(t *testing.T) {
	t.Parallel()
	images, mg, client := storeCallbackClient(t, false)
	ctx := t.Context()
	creator := agent.Agent{Name: "creator", ImageRef: "bare:latest", Cwd: t.TempDir(), Capabilities: []string{"image-creator"}}
	as := agent.NewStore(mg.cctx.Store)
	for _, ag := range []agent.Agent{creator, {Name: "plain", ImageRef: "bare:latest"}} {
		if err := as.Create(ag); err != nil {
			t.Fatal(err)
		}
	}
	work := agentdir.New(paths.New(mg.cctx.BaseDir).AgentsDir(), creator.Name).Workdir()
	parent := filepath.Join(work, "parent")
	callbackImageSource(t, parent, "capabilities: [{name: whoami}]\nskills: [{dir: ./skills/whoami}]\n")
	skill := filepath.Join(parent, "skills", "whoami")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: whoami\ndescription: Identity.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	callbackImageSource(t, filepath.Join(work, "child"), "extends: [../parent]\nimage_version: 1.2.3\n")
	callbackImageSource(t, creator.Cwd, "image_version: 4.5.6\n")
	callbackImageSource(t, filepath.Join(work, "unknown"), "capabilities: [{name: missing-capability}]\n")

	for _, tc := range []struct {
		agent, name, path string
		status            int
		code, message     string
	}{
		{"missing", "blocked", creator.Cwd, 404, modproto.CodeAgentNotFound, "agent not found"},
		{"plain", "blocked", creator.Cwd, 404, "capability_disabled", "image-creator"},
		{"creator", "blocked", "unknown", 400, "build_failed", "unknown capability"},
		{"creator", "Bad Ref", "child", 400, "build_failed", "invalid image name"},
	} {
		_, err := client.BuildAgentImage(ctx, modproto.AgentImageBuildRequest{Agent: tc.agent, Name: tc.name, Path: tc.path})
		checkStoreCallbackError(t, err, tc.status, tc.code, tc.message)
	}
	if images.Exists(image.Ref{Name: "blocked", Tag: "latest"}) {
		t.Fatal("refused build published an image")
	}
	got, err := client.BuildAgentImage(ctx, modproto.AgentImageBuildRequest{Agent: "creator", Name: "default", Path: "child"})
	if err != nil || got.Name != "default" || got.Tag != "1.2.3" || !slices.Equal(got.Tags, []string{"1.2.3", "latest"}) || got.Layers != 0 {
		t.Fatalf("default tags = %+v, %v", got, err)
	}
	for _, tag := range got.Tags {
		man, err := images.Inspect(image.Ref{Name: got.Name, Tag: tag})
		if err != nil || man.Digest != got.Digest || len(man.Capabilities) != 1 || man.Capabilities[0].Name != "whoami" {
			t.Fatalf("inherited image %s = %+v, %v", tag, man, err)
		}
	}

	got, err = client.BuildAgentImage(ctx, modproto.AgentImageBuildRequest{Agent: "creator", Name: "explicit", Tag: "stable", Path: creator.Cwd})
	if err != nil || got.Name != "explicit" || got.Tag != "stable" || !slices.Equal(got.Tags, []string{"stable"}) {
		t.Fatalf("explicit tag = %+v, %v", got, err)
	}
	man, err := images.Inspect(image.Ref{Name: got.Name, Tag: got.Tag})
	if err != nil || man.Digest != got.Digest || man.ImageVersion != "4.5.6" || images.Exists(image.Ref{Name: got.Name, Tag: "latest"}) {
		t.Fatalf("explicit image = %+v, %v", man, err)
	}
	// A refused version remains a public diagnostic despite being checked at publication.
	if err := os.WriteFile(filepath.Join(creator.Cwd, "ROLE.md"), []byte("Changed role"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = client.BuildAgentImage(ctx, modproto.AgentImageBuildRequest{Agent: "creator", Name: "explicit", Tag: "stable", Path: creator.Cwd})
	checkStoreCallbackError(t, err, 400, "build_failed", "already exists with digest")
	if _, n, err := mg.cctx.Operations.Store().List(1, 1); err != nil || n != 0 {
		t.Fatalf("agent builds created %d operations, %v", n, err)
	}
}

func TestStoreCallbackAgentImageBuildKeepsPublicationErrorsPrivate(t *testing.T) {
	t.Parallel()
	images, mg, client := storeCallbackClient(t, false)
	ag := agent.Agent{Name: "creator", ImageRef: "bare:latest", Capabilities: []string{"image-creator"}}
	if err := agent.NewStore(mg.cctx.Store).Create(ag); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	callbackImageSource(t, src, "image_version: 1.2.3\n")
	if err := images.MigrateOnce(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, tag string }{
		{"archive", ""}, {"first", "1.2.3"}, {"second", "latest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Block the archive directory with a file or a tag pointer with a directory.
			dir := filepath.Join(images.Dir, tc.name)
			if tc.tag == "" {
				if err := os.WriteFile(dir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.MkdirAll(filepath.Join(dir, "tags", tc.tag), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := client.BuildAgentImage(t.Context(), modproto.AgentImageBuildRequest{Agent: ag.Name, Name: tc.name, Path: src})
			checkStoreCallbackError(t, err, 500, "internal", "internal error")
			if strings.Contains(err.Error(), images.Dir) {
				t.Fatalf("exposed publication path: %v", err)
			}
		})
	}
}

func TestStoreCallbackAgentImageBuildInheritance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, parent     string
		status           int
		code, diagnostic string
	}{
		{"staging", "", 500, "internal", "internal error"},
		{"file blocks directory", "", 400, "build_failed", "instructions"},
		{"malformed", "image_version: invalid\n", 400, "build_failed", "image_version"},
		{"missing skill", "skills: [{dir: ./missing}]\n", 400, "build_failed", "./missing"},
		{"missing prompt", "prompts: [{file: ./missing.md}]\n", 400, "build_failed", "./missing.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, mg, client := storeCallbackClient(t, false)
			ag := agent.Agent{Name: "creator", ImageRef: "bare:latest", Capabilities: []string{"image-creator"}}
			if err := agent.NewStore(mg.cctx.Store).Create(ag); err != nil {
				t.Fatal(err)
			}
			src := t.TempDir()
			child := filepath.Join(src, "child")
			callbackImageSource(t, child, "extends: [../parent]\n")
			callbackImageSource(t, filepath.Join(src, "parent"), tc.parent)
			switch tc.name {
			case "file blocks directory":
				if err := os.WriteFile(filepath.Join(src, "parent", "instructions"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(child, "instructions"), 0o700); err != nil {
					t.Fatal(err)
				}
			case "staging":
				if err := os.WriteFile(filepath.Join(mg.cctx.BaseDir, "image-build"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := client.BuildAgentImage(t.Context(), modproto.AgentImageBuildRequest{Agent: ag.Name, Name: "inherited", Path: child})
			checkStoreCallbackError(t, err, tc.status, tc.code, tc.diagnostic)
			if strings.Contains(err.Error(), mg.cctx.BaseDir) || strings.Contains(err.Error(), "extends-") {
				t.Fatalf("exposed staging path: %v", err)
			}
		})
	}
}

func registerAutoSource(t *testing.T, mg *managerParts) {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "images", "demo")
	callbackImageSource(t, source, "image_version: 1.2.3\n")
	for _, args := range [][]string{{"init"}, {"add", "images"}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-m", "fixture"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// The automatic path must export HEAD and ignore the worktree.
	callbackImageSource(t, source, "image_version: 2.0.0\n")
	f := storefixture.New(t, mg.cctx.BaseDir, nil)
	mg.cctx.StoreSources = f.Provider
	if _, err := f.Catalog.Add(t.Context(), "team", dir, ""); err != nil {
		t.Fatal(err)
	}
}

func checkAutoOperation(t *testing.T, mg *managerParts, selector, status, code string) {
	t.Helper()
	rows, n, err := mg.cctx.Operations.Store().List(1, 2)
	if err != nil || n != 1 || len(rows) != 1 {
		t.Fatalf("operations = %+v, total %d, %v", rows, n, err)
	}
	op := rows[0]
	if op.Kind != "image.build" || op.Initiator != "auto" || op.Status != status || op.ErrorCode != code || len(op.Params) != 1 || op.Params["source"] != selector {
		t.Fatalf("unexpected operation: %+v", op)
	}
}

func TestStoreCallbackAutoBuild(t *testing.T) {
	t.Parallel()
	for _, loseReply := range []bool{false, true} {
		images, mg, client := storeCallbackClient(t, loseReply)
		registerAutoSource(t, mg)
		err := client.BuildAutoImage(t.Context(), "team/demo")
		if loseReply && !errors.Is(err, modkit.ErrStoreCallbackUnknown) || !loseReply && err != nil {
			t.Fatalf("loseReply=%v: %v", loseReply, err)
		}
		checkAutoOperation(t, mg, "team/demo", operations.StatusSucceeded, "")
		man, err := images.Inspect(image.Ref{Name: "demo", Tag: "latest"})
		if err != nil || man.ImageVersion != "1.2.3" {
			t.Fatalf("automatic build = %+v, %v", man, err)
		}
	}
}

func TestStoreCallbackAutoBuildFailure(t *testing.T) {
	t.Parallel()
	_, mg, client := storeCallbackClient(t, false)
	dir := t.TempDir()
	callbackImageSource(t, filepath.Join(dir, "images", "demo"), "")
	f := storefixture.New(t, mg.cctx.BaseDir, nil)
	mg.cctx.StoreSources = f.Provider
	if _, err := f.Catalog.Add(t.Context(), "plain", dir, ""); err != nil {
		t.Fatal(err)
	}
	err := client.BuildAutoImage(t.Context(), "plain/demo")
	checkStoreCallbackError(t, err, 409, "store_not_git", "Store plain image demo:")
	checkAutoOperation(t, mg, "plain/demo", operations.StatusFailed, "store_not_git")
}

func TestStoreCallbackAutoBuildCancelledWait(t *testing.T) {
	t.Parallel()
	images, mg, client := storeCallbackClient(t, false)
	registerAutoSource(t, mg)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := mg.cctx.Operations.Store()
	// Hold publication until the caller has abandoned its wait.
	err := image.WithRefLock("demo", func() error {
		done := make(chan error, 1)
		go func() { done <- client.BuildAutoImage(ctx, "team/demo") }()
		if !testutil.WaitFor(10*time.Second, func() bool {
			rows, _, err := store.List(1, 1)
			return err == nil && len(rows) == 1 && rows[0].Status == operations.StatusRunning
		}) {
			t.Fatal("automatic operation did not start")
		}
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("client kept waiting after cancellation")
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, modkit.ErrStoreCallbackUnknown) {
		t.Fatalf("cancelled wait: %v", err)
	}
	if !testutil.WaitFor(10*time.Second, func() bool {
		rows, _, err := store.List(1, 1)
		return err == nil && len(rows) == 1 && rows[0].Status != operations.StatusRunning
	}) {
		t.Fatal("automatic operation did not finish")
	}
	checkAutoOperation(t, mg, "team/demo", operations.StatusSucceeded, "")
	if !images.Exists(image.Ref{Name: "demo", Tag: "latest"}) {
		t.Fatal("cancelled wait stopped publication")
	}
}

func TestStoreCallbackStoreRemoved(t *testing.T) {
	t.Parallel()
	_, mg, client := storeCallbackClient(t, false)
	ctx := t.Context()
	source := t.TempDir()
	mg.setup.Source = source
	catalog := storefixture.New(t, mg.cctx.BaseDir, nil).Catalog
	if _, err := catalog.Add(ctx, "alias", source, ""); err != nil {
		t.Fatal(err)
	}
	removed, err := catalog.Remove(ctx, "alias")
	if err != nil {
		t.Fatal(err)
	}
	// A replacement registration with this name belongs to a later add.
	replacement := t.TempDir()
	if _, err := catalog.Add(ctx, "alias", replacement, ""); err != nil {
		t.Fatal(err)
	}
	if err := client.StoreRemoved(ctx, modproto.StoreRemovedRequest{Name: "other", Source: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := mg.cctx.Store.ConfigGet(onboarding.ConfigKey); err != nil || ok {
		t.Fatalf("unrelated removal: %q, %v", got, err)
	}
	if err := client.StoreRemoved(ctx, modproto.StoreRemovedRequest{Name: removed.Name, Source: removed.Source}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := mg.cctx.Store.ConfigGet(onboarding.ConfigKey); err != nil || got != onboarding.StateRemoved {
		t.Fatalf("alias removal: %q, %v", got, err)
	}
	if list, err := catalog.Registrations(ctx); err != nil || len(list) != 1 || list[0].Source != replacement {
		t.Fatalf("replacement registration = %+v, %v", list, err)
	}
}

func TestStoreCallbackStoreRemovedFailure(t *testing.T) {
	t.Parallel()
	_, mg, client := storeCallbackClient(t, false)
	if _, err := mg.cctx.Store.DB.Exec(`CREATE TRIGGER reject_marker BEFORE INSERT ON daemon_config
		BEGIN SELECT RAISE(ABORT, 'private marker failure'); END`); err != nil {
		t.Fatal(err)
	}
	err := client.StoreRemoved(t.Context(), modproto.StoreRemovedRequest{Name: onboarding.DefaultStoreName, Source: t.TempDir()})
	checkStoreCallbackError(t, err, 500, "internal", "internal error")
	if strings.Contains(err.Error(), "private marker failure") {
		t.Fatalf("exposed marker error: %v", err)
	}
}
