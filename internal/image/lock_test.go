package image

import (
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/libs/imagekit"
	"github.com/alekzonder/tariboy/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/libs/imagekit/imgstore"
)

// acquired runs lock in a goroutine and reports when it returns. The caller
// releases the lock it took through the returned unlock channel.
func acquired(lock func() func()) (got <-chan func()) {
	ch := make(chan func(), 1)
	go func() { ch <- lock() }()
	return ch
}

func mustAcquire(t *testing.T, got <-chan func(), what string) func() {
	t.Helper()
	select {
	case unlock := <-got:
		return unlock
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not proceed", what)
		return nil
	}
}

func mustWait(t *testing.T, got <-chan func(), what string) {
	t.Helper()
	select {
	case unlock := <-got:
		unlock()
		t.Fatalf("%s did not wait", what)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestLockRefDifferentNamesProceedInParallel(t *testing.T) {
	unlockA := LockRef("lock-test-a")
	defer unlockA()
	mustAcquire(t, acquired(func() func() { return LockRef("lock-test-b") }), "a second name")()
}

func TestLockRefSameNameSerializes(t *testing.T) {
	unlock := LockRef("lock-test-same")
	second := acquired(func() func() { return LockRef("lock-test-same") })
	mustWait(t, second, "the same name")
	unlock()
	mustAcquire(t, second, "the same name after release")()
}

func TestLockStoreExcludesRefLocks(t *testing.T) {
	unlockStore := LockStore()
	ref := acquired(func() func() { return LockRef("lock-test-store") })
	mustWait(t, ref, "a ref lock under the store lock")
	unlockStore()
	unlockRef := mustAcquire(t, ref, "a ref lock after the store lock")

	store := acquired(LockStore)
	mustWait(t, store, "the store lock under a ref lock")
	unlockRef()
	mustAcquire(t, store, "the store lock after the ref lock")()
}

func TestLockRefForgetsReleasedNames(t *testing.T) {
	LockRef("lock-test-forget")()
	refLocks.mu.Lock()
	defer refLocks.mu.Unlock()
	if _, ok := refLocks.names["lock-test-forget"]; ok {
		t.Fatal("a released name kept its lock entry")
	}
}

// A build migrates through MigrateOnce before it takes its name lock. Only the
// first call for a store takes the store lock, so later builds do not wait for
// other names.
func TestMigrateOnceTakesTheStoreLockOnlyFirst(t *testing.T) {
	store := &Store{Dir: t.TempDir()}
	unlockRef := LockRef("lock-test-migrate")
	first := make(chan error, 1)
	go func() { first <- store.MigrateOnce() }()
	select {
	case err := <-first:
		unlockRef()
		t.Fatalf("first migration did not wait for the store lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlockRef()
	if err := <-first; err != nil {
		t.Fatal(err)
	}

	defer LockRef("lock-test-migrate")()
	again := make(chan error, 1)
	go func() { again <- store.MigrateOnce() }()
	select {
	case err := <-again:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a migrated store took the store lock again")
	}
}

func TestStoreLocksExcludeOtherImageClients(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	unlock, err := imagekit.LockImage(s.Dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	waited := acquired(func() func() {
		u, err := s.LockRef("demo")
		if err != nil {
			t.Error(err)
		}
		return u
	})
	mustWait(t, waited, "daemon reader")
	unlock()
	release := mustAcquire(t, waited, "daemon reader after release")
	all := acquired(func() func() {
		u, err := imagekit.LockImages(s.Dir)
		if err != nil {
			t.Error(err)
		}
		return u
	})
	mustWait(t, all, "store writer")
	release()
	mustAcquire(t, all, "store writer after release")()
}

func TestListWaitsForPublication(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	seed(t, s, "demo")
	release, err := imagekit.LockImage(s.Dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	done := acquired(func() func() {
		if _, err := s.List(); err != nil {
			t.Error(err)
		}
		return func() {}
	})
	mustWait(t, done, "listing while publishing")
	release()
	mustAcquire(t, done, "listing after publish")()
}

func standaloneImage(t *testing.T, body string) archive.Image {
	t.Helper()
	img, err := archive.Assemble("demo", "", fixedClock()(), nil, []archive.PromptLayer{{Source: "./b.md", Category: "source", Base: "b.md", Body: []byte(body)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestCrossClientPublication(t *testing.T) {
	t.Parallel()
	core := &Store{Dir: t.TempDir()}
	client := imgstore.Store{Dir: core.Dir, Shared: true}
	ref := Ref{Name: "demo", Tag: "latest"}
	tag := imgstore.Ref{Name: ref.Name, Tag: ref.Tag}
	seed(t, core, ref.Name)
	first, err := client.Open(tag)
	if err != nil {
		t.Fatal(err)
	}
	data, err := core.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	second := standaloneImage(t, "second")
	publish := func() error {
		_, err := client.Publish(ref.Name, second, []string{ref.Tag})
		return err
	}
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	if got, err := core.RenderPrompt(ref); err != nil || got != "second" {
		t.Fatalf("prompt %q %v", got, err)
	}

	unlock, err := core.LockRef(ref.Name)
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(unlock)
	defer release()
	started := make(chan struct{})
	done := acquired(func() func() {
		close(started)
		err := publish()
		return func() {
			if err != nil {
				t.Errorf("standalone publication: %v", err)
			}
		}
	})
	<-started
	mustWait(t, done, "standalone publication while core holds the lock")
	_, installErr := core.InstallArchive(ref, data)
	release()
	mustAcquire(t, done, "standalone publication after release")()
	if installErr != nil {
		t.Fatal(installErr)
	}
	got, err := client.Open(tag)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := core.Resolve(ref); err != nil || id != second.Manifest.ID || got.Manifest.Digest != id {
		t.Fatalf("tag %s, archive %s: %v", id, got.Manifest.Digest, err)
	}
	for _, id := range []string{first.Manifest.ID, second.Manifest.ID} {
		if m, err := core.InspectPinned(ref, id); err != nil || m.Digest != id {
			t.Fatalf("pinned %s: %s %v", id, m.Digest, err)
		}
	}
}

func TestSharedStoreMigration(t *testing.T) {
	t.Parallel()
	core := &Store{Dir: t.TempDir()}
	seed(t, core, "demo")
	client := imgstore.Store{Dir: core.Dir, Shared: true}
	private := imgstore.Store{Dir: t.TempDir()}
	old := standaloneImage(t, "private")
	if _, err := private.Publish("demo", old, []string{"latest", "legacy"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := client.Migrate(private.Dir); err != nil {
			t.Fatal(err)
		}
		for tag, want := range map[string]string{"latest": "BODY demo", "legacy": "private"} {
			if prompt, err := core.RenderPrompt(Ref{Name: "demo", Tag: tag}); err != nil || prompt != want {
				t.Fatalf("%s: %q %v", tag, prompt, err)
			}
			if img, err := private.Open(imgstore.Ref{Name: "demo", Tag: tag}); err != nil || img.Manifest.ID != old.Manifest.ID {
				t.Fatalf("private %s: %s %v", tag, img.Manifest.ID, err)
			}
		}
	}
}
