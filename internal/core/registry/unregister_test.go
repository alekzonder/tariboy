package registry

import (
	"fmt"
	"sync"
	"testing"
)

func TestUnregisterFreesPathAndRoute(t *testing.T) {
	t.Parallel()
	r := New[*testCtx]()
	if err := r.Register(cmd("a.b", "GET", "/api/a/b")); err != nil {
		t.Fatal(err)
	}
	r.Unregister("a.b")
	if _, ok := r.Get("a.b"); ok {
		t.Fatal("unregistered command still found")
	}
	if len(r.Commands()) != 0 {
		t.Fatalf("Commands() = %+v, want empty", r.Commands())
	}
	if err := r.Register(cmd("a.c", "GET", "/api/a/b")); err != nil {
		t.Fatalf("route not freed: %v", err)
	}
	if err := r.Register(cmd("a.b", "POST", "/api/a/b")); err != nil {
		t.Fatalf("path not freed: %v", err)
	}
	r.Unregister("missing") // no-op
}

func TestUnregisterGroup(t *testing.T) {
	t.Parallel()
	r := New[*testCtx]()
	if err := r.RegisterGroup("a", "group a"); err != nil {
		t.Fatal(err)
	}
	r.UnregisterGroup("a")
	if _, ok := r.Group("a"); ok {
		t.Fatal("unregistered group still found")
	}
	if err := r.RegisterGroup("a", "again"); err != nil {
		t.Fatalf("group path not freed: %v", err)
	}
	r.UnregisterGroup("missing")
}

func TestRegistryConcurrentUse(t *testing.T) {
	t.Parallel()
	r := New[*testCtx]()
	if err := r.RegisterGroup("g", "group"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := range 50 {
				path := fmt.Sprintf("g.c%d_%d", i, j)
				if err := r.Register(cmd(path, "GET", "/api/"+path)); err != nil {
					t.Error(err)
					return
				}
				if j%2 == 0 {
					r.Unregister(path)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range 50 {
				_ = r.Commands()
				_ = r.Groups()
				_ = r.Tree()
				_, _ = r.Get("g.c0_0")
				_ = r.Validate()
			}
		}()
	}
	wg.Wait()
	if got := len(r.Commands()); got != 8*25 {
		t.Fatalf("commands = %d, want %d", got, 8*25)
	}
}
