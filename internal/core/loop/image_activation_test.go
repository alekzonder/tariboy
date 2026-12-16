package loop

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/agentskills"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/harness"
	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/testutil"
)

type imageBoundaryCall struct {
	ref    string
	digest string
}

type imageBoundaryRunner struct {
	calls   chan imageBoundaryCall
	release chan struct{}
}

// A ref can always move, so an agent whose pinned generation is gone follows
// the ref's current content. A pending assignment naming content that is not
// stored still fails instead of silently substituting another generation.
func TestPendingImageLaunchRejectsDigestDifferentFromStoredIdentity(t *testing.T) {
	t.Parallel()
	m, _, _, _ := newManager(t, &fakeRunner{})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte("trusted"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "active", Tag: "latest"}
	manifest, err := image.BuildV2(
		&imagefile.V2{SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}},
		imagefile.ResolveRoots{}, ref, m.cfg.ImgStore, time.Now, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: manifest.Digest}
	if err := m.cfg.Store.Create(ag); err != nil {
		t.Fatal(err)
	}
	if err := m.cfg.Store.SetPendingImage(ag.Name, ref.String(), strings.Repeat("0", len(manifest.Digest))); err != nil {
		t.Fatal(err)
	}
	if _, err := m.activatePendingImage(&ag); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("activation accepted content outside the stored identity: %v", err)
	}
}

func TestMutableRefActivatesAtNextLaunchGate(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	build := func(body string) image.Manifest {
		if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := image.BuildV2(&imagefile.V2{
			SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}},
		}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	first := build("first")
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: first.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	second := build("second")
	if second.Digest == first.Digest {
		t.Fatal("test setup did not replace the mutable ref")
	}
	stored, err := as.Get(ag.Name)
	if err != nil || stored.ImageDigest != first.Digest {
		t.Fatalf("agent changed before launch gate: %+v err=%v", stored, err)
	}
	localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(localDigest)) != first.Digest {
		t.Fatalf("unpacked image changed before launch gate: %q err=%v", localDigest, err)
	}
	recorder := &captureRecorder{}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images, AuditFor: func(string) Recorder { return recorder }}}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	if ag.ImageDigest != second.Digest {
		t.Fatalf("activated digest=%s want %s", ag.ImageDigest, second.Digest)
	}
	stored, err = as.Get(ag.Name)
	if err != nil || stored.ImageDigest != second.Digest {
		t.Fatalf("stored activated digest=%s err=%v want %s", stored.ImageDigest, err, second.Digest)
	}
	if _, err := images.InspectPinned(ref, first.Digest); err != nil {
		t.Fatalf("old mutable digest is not pinned-readable: %v", err)
	}
	events := recorder.snapshot()
	if len(events) != 1 || events[0].data["old_digest"] != first.Digest || events[0].data["new_digest"] != second.Digest {
		t.Fatalf("activation audit=%#v", events)
	}
}

func TestMutableRefIterationsSnapshotSourceVersion(t *testing.T) {
	t.Parallel()
	m, as, _, _ := newManager(t, &imageBoundaryRunner{calls: make(chan imageBoundaryCall, 2)})
	t.Cleanup(m.Shutdown)
	recorder := &captureRecorder{}
	m.cfg.AuditFor = func(string) Recorder { return recorder }
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	build := func(version string) image.Manifest {
		manifest, err := image.BuildV2(&imagefile.V2{
			SchemaVersion: 2, ImageVersion: version, Dir: source,
		}, imagefile.ResolveRoots{}, ref, m.cfg.ImgStore, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	wait := func(count int) []agent.Iteration {
		t.Helper()
		var iterations []agent.Iteration
		var err error
		if !testutil.WaitFor(2*time.Second, func() bool {
			iterations, err = as.ListIterations("worker")
			return err == nil && len(iterations) == count && iterations[count-1].Status == "done"
		}) {
			t.Fatalf("iterations = %#v, err = %v", iterations, err)
		}
		return iterations
	}

	first := build("1.0.0")
	if _, err := m.Run(dispatch.RunSpec{ImageRef: ref.String(), Name: "worker", Harness: "stub"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Exec("worker", "first"); err != nil {
		t.Fatal(err)
	}
	wait(1)
	second := build("2.0.0")
	if _, err := m.Exec("worker", "second"); err != nil {
		t.Fatal(err)
	}
	iterations := wait(2)
	for i, want := range []struct{ version, digest string }{{"1.0.0", first.Digest}, {"2.0.0", second.Digest}} {
		if got := iterations[i]; got.ImageRef != ref.String() || got.ImageVersion != want.version || got.ImageDigest != want.digest {
			t.Fatalf("iteration %d image snapshot = %#v", i, got)
		}
	}
	var started []capturedEvent
	for _, event := range recorder.snapshot() {
		if event.typ == "iteration_started" {
			started = append(started, event)
		}
	}
	if len(started) != 2 || started[0].data["image_version"] != "1.0.0" || started[0].data["image_digest"] != first.Digest || started[1].data["image_version"] != "2.0.0" || started[1].data["image_digest"] != second.Digest || started[0].data["image_ref"] != ref.String() || started[1].data["image_ref"] != ref.String() {
		t.Fatalf("iteration_started audits = %#v", started)
	}
}

func TestActivationWaitsForPublication(t *testing.T) {
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := &imagefile.V2{SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}
	first, err := image.BuildV2(spec, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: first.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte("uncommitted candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	published := make(chan error, 1)
	release := make(chan struct{})
	locked := make(chan error, 1)
	go func() {
		locked <- image.WithRefLock(ref.Name, func() error {
			_, buildErr := image.BuildV2(spec, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
			published <- buildErr
			if buildErr != nil {
				return buildErr
			}
			<-release
			// move the ref back, as a failed publication would
			return images.SetTag(ref, first.Digest)
		})
	}()
	if err := <-published; err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	done := make(chan error, 1)
	go func() {
		_, err := m.activatePendingImage(&ag)
		done <- err
	}()
	returnedEarly := false
	select {
	case err := <-done:
		returnedEarly = true
		if err != nil {
			t.Errorf("activation returned early with error: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-locked; err != nil {
		t.Fatal(err)
	}
	if !returnedEarly {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	stored, err := as.Get(ag.Name)
	if returnedEarly || err != nil || stored.ImageDigest != first.Digest || ag.ImageDigest != first.Digest {
		t.Fatalf("activation crossed the publication: early=%v stored=%+v in_memory=%+v err=%v", returnedEarly, stored, ag, err)
	}
}

func TestRecoveryClearsEmptyAssignmentError(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	ref := image.Ref{Name: "reviewer", Tag: "v1"}
	manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: manifest.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	if recorded, err := as.SetPendingImageErrorIfEmpty(ag.Name, "interrupted swap"); err != nil || !recorded {
		t.Fatalf("record pending error = %v, %v", recorded, err)
	}
	backup := filepath.Join(l.Root, ".image-backup")
	if err := os.Rename(l.ImageDir(), backup); err != nil {
		t.Fatal(err)
	}
	if err := images.Unpack(ref, l.ImageDir()); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	pending, err := as.PendingImage(ag.Name)
	if err != nil || pending.Error != "" {
		t.Fatalf("recovered immutable pending=%+v err=%v", pending, err)
	}
}

func TestRefDiscoveryFailureRecordsRetryablePendingError(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: first.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	archive, err := images.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	content, err := images.ArchivePath(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(content); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err == nil {
		t.Fatal("ref discovery failure did not fail activation")
	}
	pending, err := as.PendingImage(ag.Name)
	if err != nil || pending.Ref != "" || pending.Digest != "" || pending.Error == "" {
		t.Fatalf("discovery failure pending=%+v err=%v", pending, err)
	}
	stored, err := as.Get(ag.Name)
	if err != nil || stored.ImageDigest != first.Digest {
		t.Fatalf("active agent changed after discovery failure: %+v err=%v", stored, err)
	}
	localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(localDigest)) != first.Digest {
		t.Fatalf("active bytes changed after discovery failure: %q err=%v", localDigest, err)
	}
	if err := os.WriteFile(content, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	pending, err = as.PendingImage(ag.Name)
	if err != nil || pending.Ref != "" || pending.Digest != "" || pending.Error != "" {
		t.Fatalf("successful unchanged retry pending=%+v err=%v", pending, err)
	}
}

func TestRecoveredSwapShimFailureRecordsPendingImageError(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	build := func(name string) (image.Ref, image.Manifest) {
		ref := image.Ref{Name: name, Tag: "latest"}
		manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ref, manifest
	}
	activeRef, active := build("active")
	pendingRef, pendingManifest := build("pending")
	ag := agent.Agent{Name: "worker", ImageRef: activeRef.String(), ImageDigest: active.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, activeRef); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage(ag.Name, pendingRef.String(), pendingManifest.Digest); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(l.ImageDir(), filepath.Join(l.Root, ".image-backup")); err != nil {
		t.Fatal(err)
	}
	if err := images.Unpack(pendingRef, l.ImageDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(l.BinDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.BinDir(), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err == nil {
		t.Fatal("recovered swap shim failure did not fail activation")
	}
	pending, err := as.PendingImage(ag.Name)
	if err != nil || pending.Ref != pendingRef.String() || pending.Digest != pendingManifest.Digest || pending.Error == "" {
		t.Fatalf("recovered swap pending=%+v err=%v", pending, err)
	}
	stored, err := as.Get(ag.Name)
	if err != nil || stored.ImageDigest != active.Digest {
		t.Fatalf("active agent changed after recovered swap failure: %+v err=%v", stored, err)
	}
}

func TestMutableRefreshLosesToExplicitPendingDuringStaging(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	mutableRef := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	buildMutable := func(body string, capabilities []imagefile.V2Capability) image.Manifest {
		if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: source, Capabilities: capabilities, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}, imagefile.ResolveRoots{}, mutableRef, images, time.Now, func(string) (modulecaps.ResolvedCapability, error) {
			return modulecaps.ResolvedCapability{Installed: true}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	first := buildMutable("first", nil)
	explicitRef := image.Ref{Name: "explicit", Tag: "v1"}
	explicit, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, explicitRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: mutableRef.String(), ImageDigest: first.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, mutableRef); err != nil {
		t.Fatal(err)
	}
	second := buildMutable("second", []imagefile.V2Capability{{Name: "external-widget"}})
	if second.Digest == first.Digest {
		t.Fatal("test setup did not replace mutable ref")
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	recorder := &captureRecorder{}
	m := &Manager{cfg: ManagerConfig{
		AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images, AuditFor: func(string) Recorder { return recorder },
		ExternalCapabilities: func(string) (modulecaps.ResolvedCapability, error) {
			enteredOnce.Do(func() { close(entered) })
			<-release
			return modulecaps.ResolvedCapability{Installed: true}, nil
		},
	}}
	done := make(chan error, 1)
	finished := make(chan struct{})
	releaseResolver := func() { releaseOnce.Do(func() { close(release) }) }
	go func() {
		defer close(finished)
		_, err := m.activatePendingImage(&ag)
		done <- err
	}()
	t.Cleanup(func() {
		releaseResolver()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Error("blocked activation did not finish")
		}
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("automatic activation did not reach capability validation")
	}
	if err := as.SetPendingImage(ag.Name, explicitRef.String(), explicit.Digest); err != nil {
		t.Fatal(err)
	}
	releaseResolver()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("automatic activation won after explicit pending replacement")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("automatic activation did not finish after explicit replacement")
	}
	stored, err := as.Get(ag.Name)
	if err != nil || stored.ImageDigest != first.Digest {
		t.Fatalf("active agent changed after conditional promotion loss: %+v err=%v", stored, err)
	}
	localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(localDigest)) != first.Digest {
		t.Fatalf("active bytes changed after conditional promotion loss: %q err=%v", localDigest, err)
	}
	pending, err := as.PendingImage(ag.Name)
	if err != nil || pending.Ref != explicitRef.String() || pending.Digest != explicit.Digest || pending.Error != "" {
		t.Fatalf("explicit pending after conditional promotion loss=%+v err=%v", pending, err)
	}
	if events := recorder.snapshot(); len(events) != 0 {
		t.Fatalf("automatic activation audited despite rollback: %#v", events)
	}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	if ag.ImageRef != explicitRef.String() || ag.ImageDigest != explicit.Digest {
		t.Fatalf("explicit pending retry did not activate: %+v", ag)
	}
	events := recorder.snapshot()
	if len(events) != 1 || events[0].data["old_digest"] != first.Digest || events[0].data["new_digest"] != explicit.Digest {
		t.Fatalf("explicit retry audit=%#v", events)
	}
}

func TestImmutableRefRemainsPinned(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	ref := image.Ref{Name: "immutable", Tag: "v1"}
	manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: manifest.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	if ag.ImageDigest != manifest.Digest {
		t.Fatalf("immutable ref advanced to %s", ag.ImageDigest)
	}
}

func TestExplicitPendingImageBeatsMutableRefresh(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	mutableRef := image.Ref{Name: "reviewer", Tag: "latest"}
	source := t.TempDir()
	buildMutable := func(body string) image.Manifest {
		if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}, imagefile.ResolveRoots{}, mutableRef, images, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	first := buildMutable("first")
	explicitRef := image.Ref{Name: "explicit", Tag: "v1"}
	explicit, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, explicitRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: mutableRef.String(), ImageDigest: first.Digest}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, mutableRef); err != nil {
		t.Fatal(err)
	}
	_ = buildMutable("second")
	if err := as.SetPendingImage(ag.Name, explicitRef.String(), explicit.Digest); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	if ag.ImageRef != explicitRef.String() || ag.ImageDigest != explicit.Digest {
		t.Fatalf("explicit pending assignment lost to mutable refresh: %+v", ag)
	}
}

func (r *imageBoundaryRunner) Run(_ context.Context, ag agent.Agent, _, _, _ string) (Outcome, error) {
	r.calls <- imageBoundaryCall{ref: ag.ImageRef, digest: ag.ImageDigest}
	if ag.ImageRef == "image-a:latest" {
		<-r.release
	}
	return Outcome{Status: "done", DoneFlag: true}, nil
}

func TestPendingImageActivationWaitsForActiveIterationAndSnapshotsNextImage(t *testing.T) {
	t.Parallel()
	runner := &imageBoundaryRunner{calls: make(chan imageBoundaryCall, 2), release: make(chan struct{})}
	m, as, _, _ := newManager(t, runner)
	sources := make(map[string]string)
	build := func(name, body string) image.Manifest {
		source := t.TempDir()
		sources[name] = source
		if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := image.BuildV2(
			&imagefile.V2{SchemaVersion: 2, ImageVersion: map[string]string{"image-a": "1.0.0", "image-b": "2.0.0"}[name], Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}},
			imagefile.ResolveRoots{}, image.Ref{Name: name, Tag: "latest"}, m.cfg.ImgStore, time.Now, nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	aManifest := build("image-a", "prompt A")
	bManifest := build("image-b", "prompt B")
	if _, err := m.Run(dispatch.RunSpec{ImageRef: "image-a:latest", Name: "worker", Harness: "stub"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	if _, err := m.Exec("worker", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case first := <-runner.calls:
		if first.ref != "image-a:latest" || first.digest != aManifest.Digest {
			t.Fatalf("active iteration image = %#v", first)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image A iteration did not start")
	}
	if err := as.SetPendingImage("worker", "image-b:latest", bManifest.Digest); err != nil {
		t.Fatal(err)
	}
	if current, err := as.Get("worker"); err != nil || current.ImageRef != "image-a:latest" {
		t.Fatalf("active image changed during iteration: %#v, %v", current, err)
	}
	close(runner.release)
	var iterations []agent.Iteration
	var err error
	if !testutil.WaitFor(2*time.Second, func() bool {
		iterations, err = as.ListIterations("worker")
		return err == nil && len(iterations) == 1 && iterations[0].Status == "done"
	}) {
		t.Fatalf("image A iteration did not finish: %#v, %v", iterations, err)
	}
	if _, err := m.Exec("worker", "next"); err != nil {
		t.Fatal(err)
	}
	select {
	case second := <-runner.calls:
		if second.ref != "image-b:latest" || second.digest != bManifest.Digest {
			t.Fatalf("next iteration image = %#v", second)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image B iteration did not start")
	}
	if !testutil.WaitFor(2*time.Second, func() bool {
		iterations, err = as.ListIterations("worker")
		return err == nil && len(iterations) == 2 && iterations[1].Status == "done"
	}) {
		t.Fatalf("image B iteration did not finish: %#v, %v", iterations, err)
	}
	if iterations[0].ImageRef != "image-a:latest" || iterations[0].ImageVersion != "1.0.0" || iterations[0].ImageDigest != aManifest.Digest {
		t.Fatalf("first iteration snapshot = %#v", iterations[0])
	}
	if iterations[1].ImageRef != "image-b:latest" || iterations[1].ImageVersion != "2.0.0" || iterations[1].ImageDigest != bManifest.Digest || iterations[1].PromptTemplateSHA256 != bManifest.PromptTemplateSHA256 {
		t.Fatalf("second iteration snapshot = %#v", iterations[1])
	}

	// The same lifecycle continues through runnable-only portability: remove
	// B's original source, export it, import into a distinct daemon base, and
	// launch an iteration there using only the portable artifact.
	if err := os.RemoveAll(sources["image-b"]); err != nil {
		t.Fatal(err)
	}
	originBase := filepath.Dir(m.cfg.ImgStore.Dir)
	portable := imageportable.Service{
		StagingRoot: filepath.Join(originBase, "image-imports"),
		Artifacts:   imageartifact.Service{Images: m.cfg.ImgStore},
	}
	var archive bytes.Buffer
	if err := portable.Export(context.Background(), "image-b:latest", &archive); err != nil {
		t.Fatal(err)
	}
	targetRunner := &imageBoundaryRunner{calls: make(chan imageBoundaryCall, 1), release: make(chan struct{})}
	targetManager, targetAgents, _, _ := newManager(t, targetRunner)
	t.Cleanup(targetManager.Shutdown)
	targetBase := filepath.Dir(targetManager.cfg.ImgStore.Dir)
	importer := imageportable.Service{
		StagingRoot: filepath.Join(targetBase, "image-imports"),
		Artifacts:   imageartifact.Service{Images: targetManager.cfg.ImgStore},
	}
	preview, err := importer.Preview(context.Background(), bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	imported, err := importer.Apply(context.Background(), preview.ImportID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetManager.Run(dispatch.RunSpec{ImageRef: imported.Ref, Name: "imported-worker", Harness: "stub"}); err != nil {
		t.Fatal(err)
	}
	if _, err := targetManager.Exec("imported-worker", "portable run"); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-targetRunner.calls:
		if call.ref != imported.Ref || call.digest != imported.Digest {
			t.Fatalf("imported iteration image = %#v, want %s@%s", call, imported.Ref, imported.Digest)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("imported runnable image did not launch")
	}
	var listErr error
	if !testutil.WaitFor(2*time.Second, func() bool {
		iterations, listErr = targetAgents.ListIterations("imported-worker")
		return listErr == nil && len(iterations) == 1 && iterations[0].Status == "done"
	}) {
		t.Fatalf("imported iteration did not finish: %#v, %v", iterations, listErr)
	}
	if iterations[0].ImageRef != imported.Ref || iterations[0].ImageVersion != "2.0.0" || iterations[0].ImageDigest != imported.Digest || iterations[0].PromptTemplateSHA256 != bManifest.PromptTemplateSHA256 {
		t.Fatalf("imported iteration snapshot = %#v", iterations[0])
	}
}

func TestPendingImageActivationSwapsOnlyImageAndPromotes(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	build := func(name, body string, capabilityNames ...string) (image.Ref, image.Manifest) {
		source := t.TempDir()
		if err := os.WriteFile(filepath.Join(source, "p.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ref := image.Ref{Name: name, Tag: "latest"}
		declared := make([]imagefile.V2Capability, 0, len(capabilityNames))
		skills := make([]imagefile.SkillEntry, 0, len(capabilityNames))
		for _, capabilityName := range capabilityNames {
			declared = append(declared, imagefile.V2Capability{Name: capabilityName})
			skills = append(skills, imagefile.SkillEntry{Dir: filepath.Join(testSkillsDir(t), capabilityName)})
		}
		man, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: source, Capabilities: declared, Skills: skills, Prompts: []imagefile.PromptEntry{{File: "./p.md"}}}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ref, man
	}
	aRef, aMan := build("a", "A")
	bRef, bMan := build("b", "B", "tasks")
	ag := agent.Agent{Name: "worker", ImageRef: aRef.String(), ImageDigest: aMan.Digest, HarnessType: "codex", Model: "runtime-model", OnTimeout: "restart", OnError: "restart"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, aRef); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ContextPath(), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage(ag.Name, bRef.String(), bMan.Digest); err != nil {
		t.Fatal(err)
	}
	recorder := &captureRecorder{}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuditFor: func(string) Recorder { return recorder }}}
	sha, err := m.activatePendingImage(&ag)
	if err != nil {
		t.Fatal(err)
	}
	if sha.PromptTemplateSHA256 != bMan.PromptTemplateSHA256 || ag.ImageRef != bRef.String() || ag.Model != "runtime-model" {
		t.Fatalf("agent=%#v sha=%s", ag, sha)
	}
	if body, err := os.ReadFile(filepath.Join(l.ImageDir(), "prompt", "layers", "000-p.md")); err != nil || string(body) != "B" {
		t.Fatalf("layer=%q err=%v", body, err)
	}
	if body, err := os.ReadFile(l.ContextPath()); err != nil || string(body) != "keep" {
		t.Fatalf("context=%q err=%v", body, err)
	}
	pending, _ := as.PendingImage(ag.Name)
	if pending.Ref != "" {
		t.Fatalf("pending=%#v", pending)
	}
	if len(ag.Capabilities) != 1 || ag.Capabilities[0] != "tasks" {
		t.Fatalf("activated capabilities=%v", ag.Capabilities)
	}
	if _, err := os.Stat(filepath.Join(l.BinDir(), "tasks")); err != nil {
		t.Fatalf("tasks shim was not reconciled: %v", err)
	}
	events := recorder.snapshot()
	if len(events) != 1 || events[0].typ != "agent_image_activated" || events[0].source != "system" || events[0].iterID != "" || events[0].data["old_ref"] != aRef.String() || events[0].data["new_ref"] != bRef.String() {
		t.Fatalf("activation audit = %#v", events)
	}
}

func TestRecoverImageSwapRestoresDatabaseActiveImage(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l := agentdir.New(root, "worker")
	if err := os.MkdirAll(l.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	writeManifest := func(dir, name string) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"schema_version":2,"name":"`+name+`","tag":"latest"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(l.ImageDir(), "candidate")
	writeManifest(filepath.Join(l.Root, ".image-backup"), "active")
	stage := filepath.Join(l.Root, ".image-stage-abandoned")
	writeManifest(stage, "staged")
	if err := os.WriteFile(filepath.Join(l.ImageDir(), ".image-digest"), []byte("candidate-digest\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.Root, ".image-backup", ".image-digest"), []byte("active-digest\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if recovered, err := recoverImageSwap(l, "active:latest", "active-digest"); err != nil {
		t.Fatal(err)
	} else if !recovered {
		t.Fatal("swap recovery was not reported")
	}
	data, err := os.ReadFile(filepath.Join(l.ImageDir(), "manifest.json"))
	if err != nil || !strings.Contains(string(data), `"name":"active"`) {
		t.Fatalf("restored manifest=%q err=%v", data, err)
	}
	for _, path := range []string{filepath.Join(l.Root, ".image-backup"), stage} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("recovery marker survived: %s err=%v", path, err)
		}
	}
}

func TestRecoverImageSwapUsesDigestWhenManagedRefIsUnchanged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l := agentdir.New(root, "worker")
	writeImage := func(dir, digest string) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"schema_version":2,"name":"basic","tag":"latest"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".image-digest"), []byte(digest+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeImage(l.ImageDir(), "candidate-v2")
	writeImage(filepath.Join(l.Root, ".image-backup"), "active-v1")

	recovered, err := recoverImageSwap(l, "basic:latest", "active-v1")
	if err != nil {
		t.Fatal(err)
	}
	if !recovered {
		t.Fatal("same-ref swap recovery was not reported")
	}
	digest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(digest)) != "active-v1" {
		t.Fatalf("restored digest=%q err=%v", digest, err)
	}
}

func TestImageActivationCrashRecoveryReconcilesActiveShimsAfterCancel(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	build := func(name string, capabilities ...string) (image.Ref, image.Manifest) {
		declared := make([]imagefile.V2Capability, 0, len(capabilities))
		skills := make([]imagefile.SkillEntry, 0, len(capabilities))
		for _, capability := range capabilities {
			declared = append(declared, imagefile.V2Capability{Name: capability})
			skills = append(skills, imagefile.SkillEntry{Dir: filepath.Join(testSkillsDir(t), capability)})
		}
		ref := image.Ref{Name: name, Tag: "latest"}
		manifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Capabilities: declared, Skills: skills}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ref, manifest
	}
	aRef, aManifest := build("active", "loop")
	bRef, _ := build("candidate")
	ag := agent.Agent{Name: "worker", ImageRef: aRef.String(), ImageDigest: aManifest.Digest, Capabilities: []string{"loop"}, HarnessType: "codex"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, aRef); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(l.Root, ".image-backup")
	if err := os.Rename(l.ImageDir(), backup); err != nil {
		t.Fatal(err)
	}
	if err := images.Unpack(bRef, l.ImageDir()); err != nil {
		t.Fatal(err)
	}
	candidate := ag
	candidate.Capabilities = nil
	if err := agentdir.WriteShims(l, candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.BinDir(), "i-am-done")); !os.IsNotExist(err) {
		t.Fatalf("candidate loop shim survived simulated crash setup: %v", err)
	}

	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	if _, err := m.activatePendingImage(&ag); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.BinDir(), "i-am-done")); err != nil {
		t.Fatalf("active loop shim was not restored after crash recovery: %v", err)
	}
}

func TestPendingManagedImageSurvivesDaemonUpgradeBeforeActivation(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	// Each build gets its own creation second, as two daemon releases would.
	built := time.Now().Truncate(time.Second)
	managedArchive := func(version string) []byte {
		built = built.Add(time.Second)
		at := built
		store := &image.Store{Dir: t.TempDir()}
		ref := image.Ref{Name: "basic", Tag: "latest"}
		source := t.TempDir()
		prompt := filepath.Join(source, "prompt.md")
		if err := os.WriteFile(prompt, []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := image.BuildV2(&imagefile.V2{
			SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}},
		}, imagefile.ResolveRoots{}, ref, store, func() time.Time { return at }, nil); err != nil {
			t.Fatal(err)
		}
		archive, err := store.ArchiveBytes(ref)
		if err != nil {
			t.Fatal(err)
		}
		return archive
	}
	basicRef := image.Ref{Name: "basic", Tag: "latest"}
	if _, err := images.InstallArchive(basicRef, managedArchive("1.0.0")); err != nil {
		t.Fatal(err)
	}
	pendingManifest, err := images.Inspect(basicRef)
	if err != nil {
		t.Fatal(err)
	}
	activeRef := image.Ref{Name: "active", Tag: "latest"}
	activeManifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, activeRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: activeRef.String(), ImageDigest: activeManifest.Digest, HarnessType: "codex"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, activeRef); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage(ag.Name, basicRef.String(), pendingManifest.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := images.InstallArchive(basicRef, managedArchive("1.1.0")); err != nil {
		t.Fatal(err)
	}
	current, err := images.Inspect(basicRef)
	if err != nil {
		t.Fatal(err)
	}
	if current.Digest == pendingManifest.Digest {
		t.Fatal("test setup did not replace managed basic image")
	}
	m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
	sha, err := m.activatePendingImage(&ag)
	if err != nil {
		t.Fatalf("pre-upgrade pending image did not activate: %v", err)
	}
	if ag.ImageRef != basicRef.String() || ag.ImageDigest != pendingManifest.Digest || sha.PromptTemplateSHA256 != pendingManifest.PromptTemplateSHA256 {
		t.Fatalf("activated agent=%+v sha=%s; want pinned digest %s", ag, sha, pendingManifest.Digest)
	}
}

func TestPendingImageActivationFailuresPreserveActiveImageAndRecordError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		candidate     []imagefile.V2Capability
		corruptDigest bool
		blockStaging  bool
	}{
		{name: "missing capability", candidate: []imagefile.V2Capability{{Name: "external-widget"}}},
		{name: "corrupted digest", corruptDigest: true},
		{name: "staging failure", blockStaging: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
			as := agent.NewStore(db)
			images := &image.Store{Dir: filepath.Join(base, "images")}
			activeRef := image.Ref{Name: "active", Tag: "latest"}
			activeManifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, activeRef, images, time.Now, nil)
			if err != nil {
				t.Fatal(err)
			}
			candidateRef := image.Ref{Name: "candidate", Tag: "latest"}
			candidateManifest, err := image.BuildV2(
				&imagefile.V2{SchemaVersion: 2, Capabilities: tc.candidate}, imagefile.ResolveRoots{}, candidateRef, images, time.Now,
				func(string) (modulecaps.ResolvedCapability, error) {
					return modulecaps.ResolvedCapability{Installed: true}, nil
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			ag := agent.Agent{Name: "worker", ImageRef: activeRef.String(), ImageDigest: activeManifest.Digest}
			if err := as.Create(ag); err != nil {
				t.Fatal(err)
			}
			l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
			if err := agentdir.Provision(l, ag, images, activeRef); err != nil {
				t.Fatal(err)
			}
			pendingDigest := candidateManifest.Digest
			if tc.corruptDigest {
				pendingDigest = strings.Repeat("0", len(pendingDigest))
			}
			if err := as.SetPendingImage(ag.Name, candidateRef.String(), pendingDigest); err != nil {
				t.Fatal(err)
			}
			if tc.blockStaging {
				if err := os.Chmod(l.Root, 0o500); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(l.Root, 0o700)
			}
			m := &Manager{cfg: ManagerConfig{AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images}}
			if _, err := m.activatePendingImage(&ag); err == nil {
				t.Fatal("invalid pending image activated")
			}
			stored, err := as.Get(ag.Name)
			if err != nil {
				t.Fatal(err)
			}
			if stored.ImageRef != activeRef.String() || stored.ImageDigest != activeManifest.Digest {
				t.Fatalf("active image changed after activation failure: %+v", stored)
			}
			pending, err := as.PendingImage(ag.Name)
			if err != nil || pending.Ref != candidateRef.String() || pending.Error == "" {
				t.Fatalf("pending failure was not retained: %+v err=%v", pending, err)
			}
			localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
			if err != nil || strings.TrimSpace(string(localDigest)) != activeManifest.Digest {
				t.Fatalf("active local image changed: digest=%q err=%v", localDigest, err)
			}
		})
	}
}

func TestPendingImageActivationBridgeFailurePreservesActiveImage(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	activeRef := image.Ref{Name: "active", Tag: "latest"}
	activeManifest, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: t.TempDir()}, imagefile.ResolveRoots{}, activeRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	skillDir := filepath.Join(source, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pendingRef := image.Ref{Name: "pending", Tag: "latest"}
	pendingManifest, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, Dir: source,
		Skills: []imagefile.SkillEntry{{Dir: "./skills/review"}},
	}, imagefile.ResolveRoots{}, pendingRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: activeRef.String(), ImageDigest: activeManifest.Digest, HarnessType: "claude"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, activeRef); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage(ag.Name, pendingRef.String(), pendingManifest.Digest); err != nil {
		t.Fatal(err)
	}
	bridgeErr := errors.New("bridge publication failed")
	bridgeCalled := false
	m := &Manager{cfg: ManagerConfig{
		AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images,
		PrepareImageBridge: func(sourceDir, finalDir string, skills []agentskills.Metadata, plan agentdir.BridgePlan) error {
			bridgeCalled = true
			if sourceDir == filepath.Join(l.ImageDir(), "skills") {
				t.Fatal("pending bridge was prepared from the active image directory")
			}
			if len(skills) != 1 || plan.SkillDestination == "" || !strings.Contains(finalDir, pendingManifest.Digest) {
				t.Fatalf("bridge request source=%q final=%q skills=%#v plan=%#v", sourceDir, finalDir, skills, plan)
			}
			return bridgeErr
		},
	}}
	if _, err := m.activatePendingImage(&ag); !errors.Is(err, bridgeErr) {
		t.Fatalf("activation error = %v, want %v", err, bridgeErr)
	}
	if !bridgeCalled {
		t.Fatal("bridge preparer was not called")
	}
	stored, err := as.Get(ag.Name)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ImageRef != activeRef.String() || stored.ImageDigest != activeManifest.Digest {
		t.Fatalf("active identity changed: %+v", stored)
	}
	localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(localDigest)) != activeManifest.Digest {
		t.Fatalf("active image bytes changed: %q, %v", localDigest, err)
	}
	pending, err := as.PendingImage(ag.Name)
	if err != nil || !strings.Contains(pending.Error, bridgeErr.Error()) {
		t.Fatalf("pending error = %+v, %v", pending, err)
	}
}

func TestPendingImageCompatibilityFailureDoesNotPublishBridge(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	activeRef := image.Ref{Name: "active", Tag: "latest"}
	active, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2}, imagefile.ResolveRoots{}, activeRef, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	skillDir := filepath.Join(source, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pendingRef := image.Ref{Name: "pending", Tag: "latest"}
	pending, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, Dir: source,
		Capabilities: []imagefile.V2Capability{{Name: "external-widget"}},
		Skills:       []imagefile.SkillEntry{{Dir: "./skills/review"}},
	}, imagefile.ResolveRoots{}, pendingRef, images, time.Now, func(string) (modulecaps.ResolvedCapability, error) {
		return modulecaps.ResolvedCapability{Installed: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: activeRef.String(), ImageDigest: active.Digest, HarnessType: "claude"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(filepath.Join(base, "agents"), ag.Name)
	if err := agentdir.Provision(l, ag, images, activeRef); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage(ag.Name, pendingRef.String(), pending.Digest); err != nil {
		t.Fatal(err)
	}
	bridgeCalled := false
	m := &Manager{cfg: ManagerConfig{
		AgentsDir: filepath.Join(base, "agents"), Store: as, ImgStore: images,
		PrepareImageBridge: func(string, string, []agentskills.Metadata, agentdir.BridgePlan) error {
			bridgeCalled = true
			return nil
		},
	}}
	if _, err := m.activatePendingImage(&ag); err == nil || !strings.Contains(err.Error(), "external-widget") {
		t.Fatalf("activation error = %v, want unavailable capability", err)
	}
	if bridgeCalled {
		t.Fatal("incompatible candidate bridge was published")
	}
	stored, err := as.Get(ag.Name)
	if err != nil || stored.ImageRef != activeRef.String() || stored.ImageDigest != active.Digest {
		t.Fatalf("active identity changed: %+v err=%v", stored, err)
	}
	localDigest, err := os.ReadFile(filepath.Join(l.ImageDir(), ".image-digest"))
	if err != nil || strings.TrimSpace(string(localDigest)) != active.Digest {
		t.Fatalf("active image bytes changed: %q err=%v", localDigest, err)
	}
	assignment, err := as.PendingImage(ag.Name)
	if err != nil || assignment.Ref != pendingRef.String() || assignment.Digest != pending.Digest || !strings.Contains(assignment.Error, "external-widget") {
		t.Fatalf("pending assignment = %+v err=%v", assignment, err)
	}
}

func TestImageBridgeRestartReusesPublishedBridge(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	source := t.TempDir()
	skillDir := filepath.Join(source, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	manifest, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, Dir: source, Skills: []imagefile.SkillEntry{{Dir: "./skills/review"}},
	}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	harnessBin := t.TempDir()
	claudePath := filepath.Join(harnessBin, "claude")
	if err := os.WriteFile(claudePath, []byte("#!/bin/sh\necho '2.1.227 (Claude Code)'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: manifest.Digest, HarnessType: "claude", Env: map[string]string{"PATH": harnessBin}}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(base, "agents")
	l := agentdir.New(agentsDir, ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	config := ManagerConfig{AgentsDir: agentsDir, Store: as, ImgStore: images}
	first, err := (&Manager{cfg: config}).activatePendingImage(&ag)
	if err != nil {
		t.Fatal(err)
	}
	bridgeDir, err := l.ImageBridgeDir(manifest.Digest, harness.SkillAdapterContractVersion, "claude")
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(bridgeDir, "bridge-manifest.json")
	before, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (&Manager{cfg: config}).activatePendingImage(&ag)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"--plugin-dir", bridgeDir}
	if !slices.Equal(first.Skills.Args, wantArgs) || !slices.Equal(second.Skills.Args, wantArgs) {
		t.Fatalf("launch configs = %#v / %#v, want args %#v", first.Skills, second.Skills, wantArgs)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("valid bridge was republished: before=%v after=%v", before.ModTime(), after.ModTime())
	}
}

func TestStubImageSkillsNeedNoBridge(t *testing.T) {
	t.Parallel()
	called := false
	m := &Manager{cfg: ManagerConfig{PrepareImageBridge: func(string, string, []agentskills.Metadata, agentdir.BridgePlan) error {
		called = true
		return nil
	}}}
	got, err := m.prepareImageSkillBridge(agent.Agent{Name: "worker", HarnessType: "stub"}, image.Manifest{
		SchemaVersion: 2,
		Skills:        []agentskills.Metadata{{Name: "review"}},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if called || len(got.Args) != 0 || len(got.Env) != 0 || got.PromptPrefix != "" {
		t.Fatalf("stub bridge called=%v launch=%#v", called, got)
	}
}

func TestActiveCodexImageSkillBridgeNeedsNoCapabilityProbe(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	source := t.TempDir()
	skillDir := filepath.Join(source, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\nPROOF BODY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	manifest, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, Dir: source, Skills: []imagefile.SkillEntry{{Dir: "./skills/review"}},
	}, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{
		Name: "worker", ImageRef: ref.String(), ImageDigest: manifest.Digest, HarnessType: "codex",
		Env: map[string]string{"PATH": t.TempDir()},
	}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(base, "agents")
	l := agentdir.New(agentsDir, ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	activated, err := (&Manager{cfg: ManagerConfig{
		AgentsDir: agentsDir, Store: as, ImgStore: images,
	}}).activatePendingImage(&ag)
	if err != nil {
		t.Fatalf("Codex bridge required an executable/capability probe: %v", err)
	}
	if activated.Skills.PromptPrefix == "" || strings.Contains(activated.Skills.PromptPrefix, "PROOF BODY") {
		t.Fatalf("Codex prompt catalog = %q", activated.Skills.PromptPrefix)
	}
	if want := "(file: " + filepath.Join(l.ImageDir(), "skills", "review", "SKILL.md") + ")"; !strings.Contains(activated.Skills.PromptPrefix, want) ||
		strings.Contains(activated.Skills.PromptPrefix, "image-bridges") {
		t.Fatalf("Codex prompt catalog = %q, want compact path %s", activated.Skills.PromptPrefix, want)
	}
	bridgeDir, err := l.ImageBridgeDir(manifest.Digest, harness.SkillAdapterContractVersion, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bridgeDir, string(filepath.Separator)+"2"+string(filepath.Separator)+"codex") {
		t.Fatalf("Codex bridge did not use contract 2: %s", bridgeDir)
	}
	if body, err := os.ReadFile(filepath.Join(bridgeDir, "skills", "review", "SKILL.md")); err != nil || !strings.Contains(string(body), "PROOF BODY") {
		t.Fatalf("copied Codex skill = %q, %v", body, err)
	}
	for _, unwanted := range []string{filepath.Join(bridgeDir, "marketplace"), filepath.Join(bridgeDir, ".codex-plugin")} {
		if _, err := os.Stat(unwanted); !os.IsNotExist(err) {
			t.Fatalf("Codex bridge contains %s: %v", unwanted, err)
		}
	}
}

// skillAgent is an agent provisioned from a one-skill image declaring
// image_version 1.0.0, with a fake claude harness so activation builds a
// skill bridge.
type skillAgent struct {
	m        *Manager
	ag       agent.Agent
	l        agentdir.Layout
	images   *image.Store
	ref      image.Ref
	recorder *captureRecorder
}

func newSkillAgent(t *testing.T, install func(images *image.Store, ref image.Ref, archive []byte) string) skillAgent {
	t.Helper()
	base := t.TempDir()
	db := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	as := agent.NewStore(db)
	images := &image.Store{Dir: filepath.Join(base, "images")}
	source := t.TempDir()
	skillDir := filepath.Join(source, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\nBODY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	staging := &image.Store{Dir: t.TempDir()}
	if _, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, ImageVersion: "1.0.0", Dir: source, Skills: []imagefile.SkillEntry{{Dir: "./skills/review"}},
	}, imagefile.ResolveRoots{}, ref, staging, time.Now, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := staging.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	digest := install(images, ref, archive)
	harnessBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(harnessBin, "claude"), []byte("#!/bin/sh\necho '2.1.227 (Claude Code)'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ag := agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: digest, HarnessType: "claude", Env: map[string]string{"PATH": harnessBin}}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(base, "agents")
	l := agentdir.New(agentsDir, ag.Name)
	if err := agentdir.Provision(l, ag, images, ref); err != nil {
		t.Fatal(err)
	}
	recorder := &captureRecorder{}
	m := &Manager{cfg: ManagerConfig{AgentsDir: agentsDir, Store: as, ImgStore: images, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AuditFor: func(string) Recorder { return recorder }}}
	return skillAgent{m: m, ag: ag, l: l, images: images, ref: ref, recorder: recorder}
}

func installArchive(t *testing.T) func(*image.Store, image.Ref, []byte) string {
	return func(images *image.Store, ref image.Ref, archive []byte) string {
		manifest, err := images.InstallArchive(ref, archive)
		if err != nil {
			t.Fatal(err)
		}
		return manifest.Digest
	}
}

func (s skillAgent) events(typ string) []capturedEvent {
	s.recorder.mu.Lock()
	defer s.recorder.mu.Unlock()
	var out []capturedEvent
	for _, event := range s.recorder.events {
		if event.typ == typ {
			out = append(out, event)
		}
	}
	return out
}

func TestActivationRematerializesImageCopyThatDoesNotMatchItsDigest(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(t *testing.T, s skillAgent){
		// The incident: the copy kept a manifest the pinned archive no longer has.
		"manifest": func(t *testing.T, s skillAgent) {
			path := filepath.Join(s.l.ImageDir(), "manifest.json")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, bytes.Replace(body, []byte("Review changes."), []byte("Review other changes."), 1), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		// A skill file changed and no published bridge hides it.
		"skill": func(t *testing.T, s skillAgent) {
			if err := os.WriteFile(filepath.Join(s.l.ImageDir(), "skills", "review", "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\nOTHER\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(s.l.ImageBridgesDir()); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSkillAgent(t, installArchive(t))
			if _, err := s.m.activatePendingImage(&s.ag); err != nil {
				t.Fatal(err)
			}
			spoil(t, s)
			if _, err := s.m.activatePendingImage(&s.ag); err != nil {
				t.Fatalf("activation stopped on a spoiled copy: %v", err)
			}
			body, err := os.ReadFile(filepath.Join(s.l.ImageDir(), "skills", "review", "SKILL.md"))
			if err != nil || !strings.Contains(string(body), "BODY") {
				t.Fatalf("skill copy = %q, %v, want the archive's", body, err)
			}
			manifest, err := os.ReadFile(filepath.Join(s.l.ImageDir(), "manifest.json"))
			if err != nil || bytes.Contains(manifest, []byte("other changes")) {
				t.Fatalf("manifest copy = %q, %v, want the archive's", manifest, err)
			}
			events := s.events("image_rematerialized")
			if len(events) != 1 || events[0].source != "system" || events[0].data["ref"] != s.ref.String() || events[0].data["digest"] != s.ag.ImageDigest || events[0].data["cause"] == "" {
				t.Fatalf("image_rematerialized events = %+v", events)
			}
			if _, err := s.m.activatePendingImage(&s.ag); err != nil || len(s.events("image_rematerialized")) != 1 {
				t.Fatalf("a matching copy was rematerialized again: %v", err)
			}
		})
	}
}

func TestActivationStopsWhenPinnedArchiveIsGone(t *testing.T) {
	t.Parallel()
	s := newSkillAgent(t, installArchive(t))
	if err := os.WriteFile(filepath.Join(s.l.ImageDir(), "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.images.Dir, s.ref.Name, "refs", s.ag.ImageDigest+".tar.gz")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.activatePendingImage(&s.ag); err == nil {
		t.Fatal("activation succeeded without the pinned archive")
	}
	if events := s.events("image_rematerialized"); len(events) != 0 {
		t.Fatalf("image_rematerialized events = %+v", events)
	}
}

// TestAgentOnLegacyImageLaunchesUnchanged covers an agent pinned to an archive
// built before ids were content digests: its id is RefID(name, version).
func TestAgentOnLegacyImageLaunchesUnchanged(t *testing.T) {
	t.Parallel()
	s := newSkillAgent(t, func(images *image.Store, ref image.Ref, archive []byte) string {
		id := image.RefID(ref.Name, "1.0.0")
		legacy := rewriteManifestID(t, archive, id)
		refs := filepath.Join(images.Dir, ref.Name, "refs")
		if err := os.MkdirAll(refs, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(refs, id+".tar.gz"), legacy, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := images.SetTag(ref, id); err != nil {
			t.Fatal(err)
		}
		return id
	})
	if s.ag.ImageDigest != image.RefID(s.ref.Name, "1.0.0") {
		t.Fatalf("agent digest = %s, want the legacy id", s.ag.ImageDigest)
	}
	readCopy := func() (string, string, time.Time) {
		t.Helper()
		digest, err := os.ReadFile(filepath.Join(s.l.ImageDir(), ".image-digest"))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := os.ReadFile(filepath.Join(s.l.ImageDir(), "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(s.l.ImageDir())
		if err != nil {
			t.Fatal(err)
		}
		return string(digest), string(manifest), info.ModTime()
	}
	digestBefore, manifestBefore, mtimeBefore := readCopy()
	if _, err := s.m.activatePendingImage(&s.ag); err != nil {
		t.Fatalf("agent on a legacy image did not launch: %v", err)
	}
	digestAfter, manifestAfter, mtimeAfter := readCopy()
	if digestAfter != digestBefore || manifestAfter != manifestBefore || !mtimeAfter.Equal(mtimeBefore) {
		t.Fatal("activation changed the copy of a legacy image")
	}
	if events := s.events("image_rematerialized"); len(events) != 0 {
		t.Fatalf("image_rematerialized events = %+v", events)
	}
}

// rewriteManifestID sets the manifest id of a runnable archive.
func rewriteManifestID(t *testing.T, archive []byte, id string) []byte {
	t.Helper()
	in, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	tr := tar.NewReader(in)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if header.Name == "manifest.json" {
			var fields map[string]any
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			fields["id"] = id
			if body, err = json.MarshalIndent(fields, "", "  "); err != nil {
				t.Fatal(err)
			}
		}
		copied := *header
		copied.Size = int64(len(body))
		if err := tw.WriteHeader(&copied); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
