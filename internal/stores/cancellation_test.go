package stores

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// Sequential because the workflow holds the package lock and the test sets PATH.
func TestCatalogWaitCancellation(t *testing.T) {
	c, root := outdatedStore(t)
	writeWorkflow(t, root, "flow", "")
	now := time.Unix(1000, 0)
	c.Now = func() time.Time { return now }
	if _, err := c.SetAuto(t.Context(), "team", 1, []string{"alpha"}); err != nil {
		t.Fatal(err)
	}
	due := now.Add(time.Minute)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("TRACE", filepath.Join(bin, "trace"))
	for _, name := range []string{"git", "npx"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho \"$0\" >> \"$TRACE\"\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	operations := map[string]func(context.Context) error{
		"List": func(ctx context.Context) error { _, err := c.List(ctx); return err },
		"Add": func(ctx context.Context) error {
			_, err := c.Add(ctx, "other", "https://example.invalid/repo.git", "")
			return err
		},
		"Refresh":     func(ctx context.Context) error { _, err := c.Refresh(ctx, "team"); return err },
		"Detail":      func(ctx context.Context) error { _, err := c.Detail(ctx, "team"); return err },
		"Remove":      func(ctx context.Context) error { _, err := c.Remove(ctx, "team"); return err },
		"SetRef":      func(ctx context.Context) error { _, err := c.SetRef(ctx, "team", "main"); return err },
		"SetAuto":     func(ctx context.Context) error { _, err := c.SetAuto(ctx, "team", 0, nil); return err },
		"markAutoRun": func(ctx context.Context) error { return c.markAutoRun(ctx, "team", due) },
		"recordAutoResult": func(ctx context.Context) error {
			return c.recordAutoResult(ctx, "team", AutoResult{Image: "alpha"})
		},
		"RunAutoCycle": func(ctx context.Context) error {
			c.RunAutoCycle(ctx, due, func(_ context.Context, selector string) error {
				t.Errorf("unexpected build of %s", selector)
				return nil
			}, nil)
			return ctx.Err()
		},
	}
	// Wait can observe blocking only on channels created inside the bubble.
	original := catalogMu
	defer func() { catalogMu = original }()
	synctest.Test(t, func(t *testing.T) {
		catalogMu = make(catalogLock, 1)
		_, release, err := c.PrepareWorkflowBuildContext(t.Context(), "team/flow", 0)
		if err != nil {
			t.Fatal(err)
		}
		for name, run := range operations {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- run(ctx) }()
			synctest.Wait()
			if len(done) != 0 {
				t.Errorf("%s returned before cancellation", name)
			}
			cancel()
			synctest.Wait()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("%s returned %v, want cancellation", name, err)
				}
			default:
				t.Errorf("%s still waiting on the workflow source after cancellation", name)
			}
		}
		release()
		synctest.Wait()
		if data, err := os.ReadFile(os.Getenv("TRACE")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected commands %q, err = %v", data, err)
		}
		detail, err := c.Detail(t.Context(), "team")
		if err != nil || detail.Auto.IntervalMinutes != 1 || len(detail.Auto.Results) != 0 {
			t.Fatalf("catalog after release = %+v, %v", detail.Auto, err)
		}
		if policies, err := c.autoDue(t.Context(), due); err != nil || len(policies) != 1 {
			t.Fatalf("due after release = %v, %v", policies, err)
		}
	})
}

// Sequential because all catalogs share one lock.
func TestAutoCycleCancellation(t *testing.T) {
	c, root := outdatedStore(t)
	now := time.Unix(1000, 0)
	c.Now = func() time.Time { return now }
	if _, err := c.Add(t.Context(), "other", root, ""); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"team", "other"} {
		if _, err := c.SetAuto(t.Context(), name, 1, []string{"alpha", "beta"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	due := now.Add(time.Minute)
	var built []string
	c.RunAutoCycle(ctx, due, func(_ context.Context, selector string) error {
		built = append(built, selector)
		cancel()
		return errors.New("build reply lost")
	}, nil)
	if !slices.Equal(built, []string{"other/alpha"}) {
		t.Errorf("builds after cancellation = %v", built)
	}
	// The attempted Store stays marked. Only the untouched Store is due.
	policies, err := c.autoDue(t.Context(), due)
	if err != nil || len(policies) != 1 || policies[0].name != "team" {
		t.Fatalf("due after cancellation = %v, %v", policies, err)
	}
}
