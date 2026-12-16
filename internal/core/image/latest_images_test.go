package image

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestLatestImages(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	build := func(name, tag, version string) {
		t.Helper()
		src := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir(), ImageVersion: version}
		if _, err := BuildV2(src, imagefile.ResolveRoots{}, Ref{Name: name, Tag: tag}, s, fixedClock(), nil); err != nil {
			t.Fatal(err)
		}
	}
	build("other", "stable", "1.0.0")
	build("broken", "latest", "1.0.0")
	build("plain", "latest", "")
	build("ready", "latest", "1.2.3")
	if err := os.WriteFile(s.refs().TagPath("broken", "latest"), []byte("bad pointer"), 0600); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if err := s.refs().WriteTag("dangling", "latest", digest); err != nil {
		t.Fatal(err)
	}
	// A file in place of the image directory makes tag lookup fail even as root.
	if err := os.WriteFile(filepath.Join(s.Dir, "blocked"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, statErr := s.TagExists(Ref{Name: "blocked", Tag: "latest"})
	if statErr == nil {
		t.Fatal("expected blocked tag lookup to fail")
	}

	req := modproto.LatestImagesRequest{Names: []string{"other", "broken", "plain", "dangling", "blocked", "ready"}}
	got, err := s.LatestImages(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []modproto.LatestImage{
		{Name: "other", Status: "missing"},
		{Name: "broken", Status: "error", Error: "image broken:latest has an invalid tag pointer"},
		{Name: "plain", Status: "unversioned"},
		{Name: "dangling", Status: "error", Error: "image dangling:latest content " + digest + " is unavailable"},
		{Name: "blocked", Status: "error", Error: statErr.Error()},
		{Name: "ready", Status: "built", Version: "1.2.3"},
	}
	if !slices.Equal(got.Rows, want) {
		t.Fatalf("LatestImages rows = %+v, want %+v", got.Rows, want)
	}
}

func TestLatestImagesCancellationDiscardsPartialBatch(t *testing.T) {
	// Sequential because this holds a global image name lock across the read.
	s := &Store{Dir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unlock := LockRef("second")
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := s.LatestImages(ctx, modproto.LatestImagesRequest{Names: []string{"first", "second"}})
		if !errors.Is(err, context.Canceled) || len(got.Rows) != 0 {
			t.Errorf("LatestImages = %+v, %v, want no rows and cancellation", got, err)
		}
	}()
	waiting := testutil.WaitFor(time.Second, func() bool {
		refLocks.mu.Lock()
		defer refLocks.mu.Unlock()
		return refLocks.names["second"].users == 2
	})
	cancel()
	unlock()
	<-done
	if !waiting {
		t.Fatal("reader did not wait for publication of the second image")
	}
}
