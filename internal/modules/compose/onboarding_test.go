package compose

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

type fakeSetupCore struct {
	claim              modproto.SetupClaimResult
	facts              modproto.SetupFactsResult
	registrations      []modproto.SetupRegistration
	catalogErr, addErr error
	register           func(context.Context) error
	tools              modproto.SetupToolsResult
	build              func(context.Context, string) error
	lists, adds        atomic.Int32
}

func (c *fakeSetupCore) SetupClaim(context.Context) (modproto.SetupClaimResult, error) {
	claim := c.claim
	c.claim.Claimed = false
	return claim, nil
}

func (c *fakeSetupCore) SetupFacts(context.Context) (modproto.SetupFactsResult, error) {
	return c.facts, nil
}

func (c *fakeSetupCore) SetupTools(context.Context) (modproto.SetupToolsResult, error) {
	return c.tools, nil
}

func (c *fakeSetupCore) Agents(context.Context) ([]modproto.AgentView, error) {
	return []modproto.AgentView{{}}, nil
}

func (c *fakeSetupCore) SetupCatalog(ctx context.Context, setup bool) (modproto.SetupCatalogResult, error) {
	if setup {
		c.lists.Add(1)
	}
	if err := ctx.Err(); err != nil {
		return modproto.SetupCatalogResult{}, err
	}
	return modproto.SetupCatalogResult{Registrations: c.registrations}, c.catalogErr
}

func (c *fakeSetupCore) SetupRegister(ctx context.Context) (modproto.SetupRegisterResult, error) {
	c.adds.Add(1)
	if c.register != nil {
		return modproto.SetupRegisterResult{Name: "tariboy"}, c.register(ctx)
	}
	return modproto.SetupRegisterResult{Name: "tariboy"}, c.addErr
}

func (c *fakeSetupCore) SetupBuild(ctx context.Context, store string) error {
	return c.build(ctx, store)
}

func TestOnboardingRetryAndModuleRestart(t *testing.T) {
	t.Parallel()
	c := &fakeSetupCore{claim: modproto.SetupClaimResult{Source: "test", Automatic: true, Claimed: true},
		registrations: []modproto.SetupRegistration{{Name: "mine", Source: "test"}}}
	started := make(chan string, 2)
	release := make(chan struct{})
	c.build = func(ctx context.Context, name string) error {
		started <- name
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	f, err := startFirstRun(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-started:
		if name != "mine" {
			t.Fatal(name)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	f.retry()
	f.retry()
	c.facts.Tags = []modproto.SetupTag{{Tag: "latest"}}
	st, err := f.status(ctx, false)
	if err != nil || st.DefaultStore.Name != "mine" || st.StarterImage.State != "building" {
		t.Fatalf("building = %+v, %v", st, err)
	}
	close(release)
	f.wait()
	st, err = f.status(ctx, false)
	if err != nil || st.StarterImage.State != "ready" || st.StarterImage.Ref != "basic:latest" || c.lists.Load() != 1 {
		t.Fatalf("ready = %+v, %v, runs %d", st, err, c.lists.Load())
	}
	restarted, err := startFirstRun(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	restarted.wait()
	if c.lists.Load() != 1 {
		t.Fatal("module restart repeated automatic setup")
	}
}

func TestOnboardingRestartBeforeCompletion(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"registration", "publication"} {
		t.Run(stage, func(t *testing.T) {
			c := &fakeSetupCore{claim: modproto.SetupClaimResult{Source: "test", Automatic: true, Claimed: true}}
			registered := []modproto.SetupRegistration{{Name: "tariboy", Source: "test"}}
			ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
			defer stop()
			started := make(chan struct{})
			block := func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}
			if stage == "registration" {
				c.register = block
			} else {
				c.registrations = registered
				c.build = func(ctx context.Context, _ string) error { return block(ctx) }
			}
			first, err := startFirstRun(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			stop()
			first.wait()

			c.register = func(context.Context) error { c.registrations = registered; return nil }
			c.build = func(context.Context, string) error {
				c.facts.Tags = []modproto.SetupTag{{Tag: "latest"}}
				return nil
			}
			restarted, err := startFirstRun(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			restarted.wait()
			st, err := restarted.status(t.Context(), false)
			if err != nil || c.lists.Load() != 1 {
				t.Fatalf("restart replayed setup or failed: runs %d, %v", c.lists.Load(), err)
			}
			if stage == "registration" {
				if st.DefaultStore.State != "failed" || st.DefaultStore.Error == "" {
					t.Fatalf("interrupted registration: %+v", st)
				}
			} else if st.DefaultStore.State != "registered" || st.StarterImage.State != "failed" || st.StarterImage.Error == "" {
				t.Fatalf("interrupted publication: %+v", st)
			}

			restarted.retry()
			restarted.wait()
			st, err = restarted.status(t.Context(), false)
			if err != nil || st.DefaultStore.State != "registered" || st.StarterImage.State != "ready" || c.lists.Load() != 2 {
				t.Fatalf("explicit retry: %+v, %v, runs %d", st, err, c.lists.Load())
			}
		})
	}
}

func TestOnboardingOffCacheRefreshAndPublishedTags(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := &fakeSetupCore{claim: modproto.SetupClaimResult{Source: "test"},
			tools: modproto.SetupToolsResult{Harnesses: []modproto.SetupTool{{Name: "claude", Install: "install Claude"}}}}
		f, err := startFirstRun(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		c.facts.Tags = []modproto.SetupTag{{Tag: "new", BuiltAt: "2026-03"}, {Tag: "old", BuiltAt: "2026-02"}}
		read := func(refresh bool) OnboardingStatus {
			st, err := f.status(t.Context(), refresh)
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		st := read(false)
		if !strings.Contains(st.DefaultStore.Error, "TARIBOY_ONBOARDING=off") || st.DefaultStore.Source != "test" || st.Agents != 1 {
			t.Fatalf("off = %+v", st)
		}
		if st.StarterImage.Ref != "basic:new" || st.StarterImage.State != "skipped" || st.Harnesses[0].Type != "claude" || st.Harnesses[0].Found {
			t.Fatalf("off = %+v", st)
		}
		c.tools.Harnesses[0].Found = true
		if read(false).Harnesses[0].Found || !read(true).Harnesses[0].Found {
			t.Fatal("refresh ignored or harness lookup not cached")
		}
		c.tools.Harnesses[0].Found = false
		c.facts.Tags = append(c.facts.Tags, modproto.SetupTag{Tag: "latest", BuiltAt: "2026-01"})
		time.Sleep(5*time.Minute + time.Second) // Advance synctest's clock beyond the cache lifetime.
		c.catalogErr = modproto.ModuleUnavailable("stores")
		st = read(false)
		if st.Harnesses[0].Found || st.StarterImage.Ref != "basic:latest" || st.DefaultStore.Error != "module stores is unavailable" || c.lists.Load() != 0 || c.adds.Load() != 0 {
			t.Fatalf("unavailable = %+v", st)
		}
	})
}

func TestOnboardingRetryAfterFailureAndRemoval(t *testing.T) {
	t.Parallel()
	c := &fakeSetupCore{claim: modproto.SetupClaimResult{Source: "test"},
		tools: modproto.SetupToolsResult{Tools: []modproto.SetupTool{{Name: "git", Install: "install Git"}, {Name: "npx", Install: "install Node.js"}}}}
	f, err := startFirstRun(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	retry := func() OnboardingStatus {
		f.retry()
		f.wait()
		st, err := f.status(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	c.addErr = errors.New("clone failed")
	st := retry()
	if st.DefaultStore.Error != "git is missing: install Git; clone failed" || c.adds.Load() != 1 || st.StarterImage.State != "pending" {
		t.Fatalf("failed = %+v", st)
	}
	c.addErr = nil
	c.build = func(context.Context, string) error { return errors.New("build failed") }
	if st := retry(); st.StarterImage.Error != "npx is missing: install Node.js; build failed" {
		t.Fatalf("build = %+v", st)
	}
	c.facts.Marker = "removed"
	if st := retry(); st.DefaultStore.State != "removed" || c.adds.Load() != 2 {
		t.Fatalf("removed = %+v, attempts %d", st, c.adds.Load())
	}
}

func TestOnboardingStopsWithModule(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started := make(chan struct{})
		c := &fakeSetupCore{claim: modproto.SetupClaimResult{Automatic: true, Claimed: true}}
		c.build = func(ctx context.Context, _ string) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		f, err := startFirstRun(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		<-started
		cancel()
		f.wait()
		f.retry()
		f.wait()
		if c.lists.Load() != 1 {
			t.Fatal("setup ran after module shutdown")
		}
	})
}
