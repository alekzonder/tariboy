package compose

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

type OnboardingDefaultStore struct {
	State  string `json:"state"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Error  string `json:"error,omitempty"`
}

type OnboardingStarterImage struct {
	State string `json:"state"`
	Ref   string `json:"ref,omitempty"`
	Error string `json:"error,omitempty"`
}

type OnboardingHarness struct {
	Type    string `json:"type"`
	Found   bool   `json:"found"`
	Install string `json:"install"`
}

type OnboardingStatus struct {
	DefaultStore OnboardingDefaultStore `json:"default_store"`
	StarterImage OnboardingStarterImage `json:"starter_image"`
	Harnesses    []OnboardingHarness    `json:"harnesses"`
	Agents       int                    `json:"agents"`
}

type setupCore interface {
	SetupClaim(context.Context) (modproto.SetupClaimResult, error)
	SetupCatalog(context.Context, bool) (modproto.SetupCatalogResult, error)
	SetupFacts(context.Context) (modproto.SetupFactsResult, error)
	SetupTools(context.Context) (modproto.SetupToolsResult, error)
	SetupRegister(context.Context) (modproto.SetupRegisterResult, error)
	SetupBuild(context.Context, string) error
	Agents(context.Context) ([]modproto.AgentView, error)
}

type firstRun struct {
	ctx      context.Context
	core     setupCore
	settings modproto.SetupClaimResult

	workers           sync.WaitGroup
	mu                sync.Mutex
	running, starting bool
	interrupted       bool
	storeErr          string
	starter           OnboardingStarterImage

	cacheMu   sync.Mutex
	harnesses []OnboardingHarness
	checkedAt time.Time
}

func newFirstRun(ctx context.Context, core *modkit.Client) (*firstRun, error) {
	return startFirstRun(ctx, core)
}

func startFirstRun(ctx context.Context, core setupCore) (*firstRun, error) {
	settings, err := core.SetupClaim(ctx)
	if err != nil {
		return nil, err
	}
	f := &firstRun{ctx: ctx, core: core, settings: settings}
	if settings.Claimed {
		f.start(settings.CatalogStartupWait)
	} else if settings.Automatic {
		// The previous process spent this daemon's claim. Trust completed
		// results, but no worker here can finish a missing step without Retry.
		f.interrupted = true
	}
	return f, nil
}

// The module drains admitted requests before waiting for its background work.
func (f *firstRun) wait()  { f.workers.Wait() }
func (f *firstRun) retry() { f.start(0) }

// Setup outlives the operator request. Only the automatic start polls Stores.
func (f *firstRun) start(wait time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running || f.ctx.Err() != nil {
		return
	}
	f.interrupted = false
	f.running = true
	f.starting = wait > 0
	f.workers.Go(func() {
		err := f.run(wait)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.running, f.starting = false, false
		f.storeErr = ""
		if err != nil {
			f.storeErr = err.Error()
		}
	})
}

func (f *firstRun) waitForCatalog(wait time.Duration) error {
	ctx, cancel := context.WithTimeout(f.ctx, wait)
	defer cancel()
	for {
		_, err := f.core.SetupCatalog(ctx, false)
		if !modproto.IsModuleUnavailable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (f *firstRun) run(wait time.Duration) error {
	if wait > 0 {
		if err := f.waitForCatalog(wait); err != nil {
			return err
		}
		f.mu.Lock()
		f.starting = false
		f.mu.Unlock()
	}
	store, err := f.findDefault(f.ctx, true)
	if err != nil {
		return err
	}
	facts, err := f.core.SetupFacts(f.ctx)
	if err != nil {
		return err
	}
	if store.Name == "" {
		if facts.Marker == "removed" {
			return nil
		}
		added, err := f.core.SetupRegister(f.ctx)
		if err != nil {
			return f.withToolHint(err, "git")
		}
		if added.Removed {
			return nil
		}
		store.Name = added.Name
		// A slow registration can outlive a separate starter build.
		facts, err = f.core.SetupFacts(f.ctx)
		if err != nil {
			return err
		}
	}
	if len(facts.Tags) != 0 {
		return nil
	}
	f.mu.Lock()
	f.starter = OnboardingStarterImage{State: "building"}
	f.mu.Unlock()
	starter := OnboardingStarterImage{State: "ready", Ref: modproto.StarterImage + ":latest"}
	if err := f.core.SetupBuild(f.ctx, store.Name); err != nil {
		starter = OnboardingStarterImage{State: "failed", Error: f.withToolHint(err, "npx").Error()}
	}
	f.mu.Lock()
	f.starter = starter
	f.mu.Unlock()
	return nil
}

func (f *firstRun) withToolHint(err error, name string) error {
	if tools, e := f.core.SetupTools(f.ctx); e == nil {
		for _, tool := range tools.Tools {
			if tool.Name == name && !tool.Found {
				return fmt.Errorf("%s is missing: %s; %w", name, tool.Install, err)
			}
		}
	}
	return err
}

func (f *firstRun) findDefault(ctx context.Context, setup bool) (modproto.SetupRegistration, error) {
	list, err := f.core.SetupCatalog(ctx, setup)
	if err != nil {
		return modproto.SetupRegistration{}, err
	}
	for _, r := range list.Registrations {
		if r.Name == modproto.DefaultStoreName || r.Source == f.settings.Source || r.Source == modproto.DefaultStoreSource {
			return r, nil
		}
	}
	return modproto.SetupRegistration{}, nil
}

func (f *firstRun) status(ctx context.Context, refresh bool) (OnboardingStatus, error) {
	store, listErr := f.findDefault(ctx, false)
	facts, err := f.core.SetupFacts(ctx)
	if err != nil {
		return OnboardingStatus{}, err
	}
	harnesses, err := f.harnessList(ctx, refresh)
	if err != nil {
		return OnboardingStatus{}, err
	}
	agents, err := f.core.Agents(ctx)
	if err != nil {
		return OnboardingStatus{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return OnboardingStatus{
		DefaultStore: f.storeStatus(store, listErr, facts.Marker),
		StarterImage: f.starterStatus(store.Name != "", facts.Tags),
		Harnesses:    harnesses,
		Agents:       len(agents),
	}, nil
}

func (f *firstRun) storeStatus(store modproto.SetupRegistration, err error, marker string) OnboardingDefaultStore {
	if store.Name != "" {
		return OnboardingDefaultStore{State: "registered", Name: store.Name, Source: store.Source}
	}
	st := OnboardingDefaultStore{State: "pending", Name: modproto.DefaultStoreName, Source: f.settings.Source}
	switch {
	case err != nil:
		if !f.starting || !modproto.IsModuleUnavailable(err) {
			st.State, st.Error = "failed", err.Error()
		}
	case marker == "removed":
		st.State = "removed"
	case f.running:
	case f.storeErr != "":
		st.State, st.Error = "failed", f.storeErr
	case f.interrupted:
		st.State, st.Error = "failed", "automatic setup was interrupted before Store registration. Retry setup."
	case !f.settings.Automatic:
		st.State, st.Error = "failed", "automatic setup is turned off (TARIBOY_ONBOARDING=off)"
	}
	return st
}

func (f *firstRun) starterStatus(found bool, tags []modproto.SetupTag) OnboardingStarterImage {
	if f.starter.State == "building" {
		return f.starter
	}
	if len(tags) != 0 {
		newest := tags[0]
		for _, tag := range tags {
			if tag.Tag == "latest" {
				newest = tag
				break
			}
			if tag.BuiltAt > newest.BuiltAt {
				newest = tag
			}
		}
		st := OnboardingStarterImage{State: "skipped", Ref: modproto.StarterImage + ":" + newest.Tag}
		if f.starter.State == "ready" {
			st.State = "ready"
		}
		return st
	}
	if f.starter.State == "failed" {
		return f.starter
	}
	st := OnboardingStarterImage{State: "pending"}
	if !found {
		st.Error = "the starter image waits for the Tariboy Store"
	} else if f.interrupted {
		st.State, st.Error = "failed", "automatic setup was interrupted before the starter image was published. Retry setup."
	}
	return st
}

func (f *firstRun) harnessList(ctx context.Context, refresh bool) ([]OnboardingHarness, error) {
	f.cacheMu.Lock()
	defer f.cacheMu.Unlock()
	if !refresh && f.harnesses != nil && time.Since(f.checkedAt) <= 5*time.Minute {
		return f.harnesses, nil
	}
	tools, err := f.core.SetupTools(ctx)
	if err != nil {
		return nil, err
	}
	f.harnesses = make([]OnboardingHarness, len(tools.Harnesses))
	for i, h := range tools.Harnesses {
		f.harnesses[i] = OnboardingHarness{Type: h.Name, Found: h.Found, Install: h.Install}
	}
	f.checkedAt = time.Now()
	return f.harnesses, nil
}
