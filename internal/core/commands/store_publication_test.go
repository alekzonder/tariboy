package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func storePublicationFixture(t *testing.T, wrap func(http.Handler) http.Handler) *storeModule {
	t.Helper()
	c := startStores(t, localCtx(t), nil, wrap)
	root := t.TempDir()
	writeImageV2(t, filepath.Join(root, "images", "demo"), "2.0.0")
	if _, err := c.call(t, "store.add", registry.Params{"name": "team", "source": root}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStoreBuildLostConfirmation(t *testing.T) {
	t.Parallel()
	var confirms atomic.Int32
	c := storePublicationFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == storeproto.ConfirmPath {
				confirms.Add(1)
				next.ServeHTTP(httptest.NewRecorder(), r)
				panic(http.ErrAbortHandler)
			}
			next.ServeHTTP(w, r)
		})
	})
	_, err := cmdHandler(t, "image.build")(c.Ctx, registry.Params{"source": "team/demo"})
	userError(t, err, "module_unavailable", http.StatusServiceUnavailable)
	if confirms.Load() != 1 || imageStore(c.Ctx).Exists(image.Ref{Name: "demo", Tag: "latest"}) {
		t.Fatalf("confirmations: %d, expected one and no publication", confirms.Load())
	}
}

func TestStoreBuildSurvivesCanceledWait(t *testing.T) {
	t.Parallel()
	wait, cancel := context.WithCancel(t.Context())
	defer cancel()
	resume := make(chan struct{})
	c := storePublicationFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == storeproto.ConfirmPath {
				cancel()
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	_, err := registry.Call(c.Ctx, wait, imageBuild(), registry.Params{"source": "team/demo", "wait": true})
	close(resume)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("wait = %v", err)
	}
	if op := finishedOperation(t, c.Ctx, 1); op.Status != operations.StatusSucceeded || op.ImageResult == nil {
		t.Fatalf("build = %+v", op)
	}
}

// Sequential because the process-wide Store lock and image migration lock
// must remain available while this test holds the target name.
func TestStoreBuildWithdrawalWhileWaitingForName(t *testing.T) {
	c := storePublicationFixture(t, nil)
	if err := imageStore(c.Ctx).MigrateOnce(); err != nil {
		t.Fatal(err)
	}
	unlock := image.LockRef("demo")
	started, err := callCommand(t, c.Ctx, "image.build", registry.Params{"source": "team/demo"})
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	id := started.(OperationStarted).Operation.ID
	waiting := testutil.WaitFor(5*time.Second, func() bool {
		log, err := callCommand(t, c.Ctx, "operation.log", registry.Params{"id": fmt.Sprint(id)})
		return err == nil && strings.Contains(log.(OperationLog).Content, "wait for the lock of image demo")
	})
	c.host.Stop()
	unlock()
	op := finishedOperation(t, c.Ctx, id)
	if !waiting || op.ErrorCode != "module_unavailable" || strings.Contains(operationLogText(t, c.Ctx, id), "build layers") {
		t.Fatalf("waiting=%t, operation=%+v", waiting, op)
	}
}

func TestStoreBuildWithdrawalRestoresAllTags(t *testing.T) {
	t.Parallel()
	var checks atomic.Int32
	tags := []string{"v1", "latest"}
	ready := make(chan *storeModule, 1)
	c := storePublicationFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == storeproto.CheckPath && checks.Add(1) == 3 {
				c := <-ready
				for _, tag := range tags {
					man, err := imageStore(c.Ctx).Inspect(image.Ref{Name: "demo", Tag: tag})
					if err != nil || man.ImageVersion != "2.0.0" {
						t.Errorf("before withdrawal %s: %q, %v", tag, man.ImageVersion, err)
					}
				}
				// The writer must still be free.
				ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
				defer cancel()
				if err := c.Store.DB.PingContext(ctx); err != nil {
					t.Errorf("writer during check: %v", err)
				}
				c.host.Stop()
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	src := t.TempDir()
	writeImageV2(t, src, "1.0.0")
	ready <- c
	build := cmdHandler(t, "image.build")
	if _, err := build(c.Ctx, registry.Params{"name": "demo", "tag": tags, "path": src}); err != nil {
		t.Fatal(err)
	}
	state := func() []persistedImageBuildState {
		return []persistedImageBuildState{
			persistedImageState(t, c.Ctx, image.Ref{Name: "demo", Tag: "v1"}),
			persistedImageState(t, c.Ctx, image.Ref{Name: "demo", Tag: "latest"}),
		}
	}
	before := state()
	_, err := build(c.Ctx, registry.Params{"source": "team/demo", "tag": tags})
	userError(t, err, "module_unavailable", http.StatusServiceUnavailable)
	if checks.Load() != 3 || !reflect.DeepEqual(before, state()) {
		t.Fatalf("publication not rolled back after %d checks", checks.Load())
	}
}
