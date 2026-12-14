// Package onboarding sets up a fresh daemon without user action: it registers
// the default Store, builds the starter image from it, and reports the state
// of both together with the harness CLIs found on the daemon PATH.
package onboarding

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/modproto"
	storedb "github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/toolcheck"
)

// The default Store and its starter image. These are the single source of
// truth for the name and the URL.
const (
	DefaultStoreName   = "tariboy"
	DefaultStoreSource = "https://github.com/alekzonder/tariboy-store.git"
	StarterImage       = "basic"
)

// ConfigKey records the outcome of the default Store registration in the
// daemon config: registered, failed or removed. Absent means never tried.
const ConfigKey = "onboarding.default_store"

// The default Store and starter image states.
const (
	StateRegistered = "registered"
	StateFailed     = "failed"
	StateRemoved    = "removed"
	StatePending    = "pending"
	StateReady      = "ready"
	StateBuilding   = "building"
	StateSkipped    = "skipped"
)

const harnessTTL = 5 * time.Minute

const offError = "automatic setup is turned off (TARIBOY_ONBOARDING=off)"

const waitsForStore = "the starter image waits for the Tariboy Store"

// DefaultStore is the state of the default Store registration.
type DefaultStore struct {
	State  string `json:"state"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Error  string `json:"error,omitempty"`
}

// Starter is the state of the starter image.
type Starter struct {
	State string `json:"state"`
	Ref   string `json:"ref,omitempty"`
	Error string `json:"error,omitempty"`
}

// Status is the onboarding state of one daemon. The agent count is added by
// the command that reports it.
type Status struct {
	DefaultStore DefaultStore
	StarterImage Starter
	Harnesses    []toolcheck.Harness
}

// Catalog supplies Store setup and a lightweight registration read for status.
type Catalog interface {
	List(ctx context.Context) ([]storeproto.Registration, error)
	Add(ctx context.Context, name, source, ref string) (storeproto.Registration, error)
	Registrations(ctx context.Context) ([]storeproto.Registration, error)
}

// Service runs the first-run routine and reports its state. Errors stay in
// memory; only the registration outcome is persisted under ConfigKey.
type Service struct {
	DB      *storedb.Store
	Catalog Catalog
	Images  *image.Store
	// Build builds a Store image selector through the operator build path.
	Build func(ctx context.Context, selector string) error
	// Source is the default Store source; tests point it at a directory.
	Source string
	// Off skips the routine at start. An explicit Retry still runs it.
	Off bool
	// CatalogStartupWait is nonzero only when the host expects a verified
	// Stores provider to start. Only automatic setup waits for readiness.
	CatalogStartupWait time.Duration
	Log                *slog.Logger

	mu        sync.Mutex
	base      context.Context
	running   bool
	starting  bool
	closed    bool
	retries   sync.WaitGroup
	storeErr  string
	starter   Starter
	harnesses []toolcheck.Harness
	checkedAt time.Time
}

// Start runs the routine once unless Off, then serves retries until ctx ends
// and waits for them.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.base = ctx
	auto := !s.Off && !s.running
	if auto {
		s.running = true
		s.starting = s.CatalogStartupWait > 0
	}
	s.mu.Unlock()
	if auto {
		s.run(ctx)
	}
	<-ctx.Done()
	// Retry checks closed under mu, so no Add runs after this point.
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.retries.Wait()
}

func (s *Service) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.base != nil
}

// Retry starts the routine in the background unless it already runs, and
// returns the current status.
func (s *Service) Retry(ctx context.Context) Status {
	s.mu.Lock()
	base := s.base
	if base != nil && !s.closed && !s.running {
		s.running = true
		s.retries.Go(func() { s.run(base) })
	}
	s.mu.Unlock()
	return s.Status(ctx, false)
}

// Run registers the default Store and builds the starter image when they are
// missing. A call while another run is active returns at once.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	s.run(ctx)
}

func (s *Service) run(ctx context.Context) {
	defer func() {
		s.mu.Lock()
		s.running, s.starting = false, false
		s.mu.Unlock()
	}()
	if s.starting {
		if err := s.waitForCatalog(ctx); err != nil {
			s.fail(err)
			return
		}
		s.mu.Lock()
		s.starting = false
		s.mu.Unlock()
	}
	if store, ok := s.ensureStore(ctx); ok {
		s.ensureStarter(ctx, store.Name)
	}
}

// Probe only the side-effect-free read. Once it succeeds the setup calls
// run exactly once with the worker's own context.
func (s *Service) waitForCatalog(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.CatalogStartupWait)
	defer cancel()
	for {
		_, err := s.Catalog.Registrations(ctx)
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

func (s *Service) ensureStore(ctx context.Context) (storeproto.Registration, bool) {
	found, ok, err := s.findDefault(ctx, s.Catalog.List)
	if err != nil {
		s.fail(err)
		return storeproto.Registration{}, false
	}
	if ok {
		key, _, err := s.DB.ConfigGet(ConfigKey)
		if err != nil {
			s.fail(err)
			return storeproto.Registration{}, false
		}
		if key == "" && !s.recordSetup(StateRegistered) {
			return storeproto.Registration{}, false
		}
		return found, true
	}
	added, registered, err := s.RegisterDefault(ctx)
	if err != nil {
		s.fail(err)
		return storeproto.Registration{}, false
	}
	if registered {
		s.mu.Lock()
		s.storeErr = ""
		s.mu.Unlock()
	}
	return added, registered
}

// RegisterDefault attempts one registration after setup found no matching
// Store. A removal before the call or during it returns false.
func (s *Service) RegisterDefault(ctx context.Context) (storeproto.Registration, bool, error) {
	key, _, err := s.DB.ConfigGet(ConfigKey)
	if err != nil || key == StateRemoved {
		return storeproto.Registration{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return storeproto.Registration{}, false, err
	}
	added, err := s.Catalog.Add(ctx, DefaultStoreName, s.source(), "")
	if err != nil {
		s.recordSetup(StateFailed)
		return storeproto.Registration{}, false, withToolHint(err, "git")
	}
	if !s.recordSetup(StateRegistered) {
		return storeproto.Registration{}, false, nil
	}
	return added, true, nil
}

func (s *Service) ensureStarter(ctx context.Context, storeName string) {
	if _, ok := s.basicRef(); ok {
		return
	}
	s.setStarter(Starter{State: StateBuilding})
	if err := s.Build(ctx, storeName+"/"+StarterImage); err != nil {
		s.setStarter(Starter{State: StateFailed, Error: withToolHint(err, "npx").Error()})
		return
	}
	s.setStarter(Starter{State: StateReady, Ref: StarterImage + ":latest"})
}

// Status reads the current state using Store registrations, the daemon
// config, the image list and the harness cache.
func (s *Service) Status(ctx context.Context, refresh bool) Status {
	store, found, err := s.findDefault(ctx, s.Catalog.Registrations)
	st := Status{DefaultStore: s.storeStatus(store, found, err), Harnesses: s.harnessList(refresh)}
	st.StarterImage = s.starterStatus(found)
	return st
}

func (s *Service) storeStatus(store storeproto.Registration, found bool, listErr error) DefaultStore {
	if found {
		return DefaultStore{State: StateRegistered, Name: store.Name, Source: store.Source}
	}
	out := DefaultStore{State: StatePending, Name: DefaultStoreName, Source: s.source()}
	if listErr != nil {
		s.mu.Lock()
		starting := s.starting
		s.mu.Unlock()
		if starting && modproto.IsModuleUnavailable(listErr) {
			return out
		}
		out.State, out.Error = StateFailed, listErr.Error()
		return out
	}
	if key, _, _ := s.DB.ConfigGet(ConfigKey); key == StateRemoved {
		out.State = StateRemoved
		return out
	}
	s.mu.Lock()
	running, storeErr := s.running, s.storeErr
	s.mu.Unlock()
	switch {
	case running:
	case storeErr != "":
		out.State, out.Error = StateFailed, storeErr
	case s.Off:
		// The routine never runs by itself here; failed tells the UI to stop
		// waiting and offer Retry.
		out.State, out.Error = StateFailed, offError
	}
	return out
}

func (s *Service) starterStatus(storeFound bool) Starter {
	s.mu.Lock()
	mem := s.starter
	s.mu.Unlock()
	// The build publishes basic before it returns.
	if mem.State == StateBuilding {
		return mem
	}
	if ref, ok := s.basicRef(); ok {
		if mem.State == StateReady {
			return Starter{State: StateReady, Ref: ref}
		}
		return Starter{State: StateSkipped, Ref: ref}
	}
	if mem.State == StateFailed {
		return mem
	}
	if !storeFound {
		return Starter{State: StatePending, Error: waitsForStore}
	}
	return Starter{State: StatePending}
}

// basicRef returns basic:latest when it exists, else the newest basic tag.
func (s *Service) basicRef() (string, bool) {
	list, err := s.Images.List()
	if err != nil {
		return "", false
	}
	var newest image.Manifest
	for _, m := range list {
		if m.Name != StarterImage {
			continue
		}
		if m.Tag == "latest" {
			return m.Name + ":" + m.Tag, true
		}
		if newest.Name == "" || m.BuiltAt > newest.BuiltAt {
			newest = m
		}
	}
	if newest.Name == "" {
		return "", false
	}
	return newest.Name + ":" + newest.Tag, true
}

func (s *Service) harnessList(refresh bool) []toolcheck.Harness {
	s.mu.Lock()
	defer s.mu.Unlock()
	if refresh || s.harnesses == nil || time.Since(s.checkedAt) > harnessTTL {
		s.harnesses, s.checkedAt = toolcheck.Harnesses(), time.Now()
	}
	return append([]toolcheck.Harness(nil), s.harnesses...)
}

func (s *Service) findDefault(ctx context.Context, list func(context.Context) ([]storeproto.Registration, error)) (storeproto.Registration, bool, error) {
	all, err := list(ctx)
	if err != nil {
		return storeproto.Registration{}, false, err
	}
	for _, store := range all {
		if IsDefault(store, s.source()) {
			return store, true, nil
		}
	}
	return storeproto.Registration{}, false, nil
}

// DefaultSource is the source the service registers the default Store from.
func (s *Service) DefaultSource() string { return s.source() }

func (s *Service) source() string {
	if s.Source == "" {
		return DefaultStoreSource
	}
	return s.Source
}

func (s *Service) fail(err error) {
	s.mu.Lock()
	s.storeErr = err.Error()
	s.mu.Unlock()
	s.warn("register default Store", err)
}

func (s *Service) setStarter(st Starter) {
	s.mu.Lock()
	s.starter = st
	s.mu.Unlock()
	if st.State == StateFailed && s.Log != nil {
		s.Log.Warn("build starter image", "err", st.Error)
	}
}

// recordSetup returns false if removal superseded this result. Serialize
// just the conditional write with MarkRemoved, never the catalog calls.
func (s *Service) recordSetup(value string) bool {
	result, err := s.DB.DB.Exec(`INSERT INTO daemon_config(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
		WHERE daemon_config.value != ?`, ConfigKey, value, StateRemoved)
	if err != nil {
		s.warn("record default Store state", err)
		return true // Recording the setup outcome is best effort.
	}
	n, err := result.RowsAffected()
	return err != nil || n != 0
}

func (s *Service) warn(msg string, err error) {
	if s.Log != nil {
		s.Log.Warn(msg, "err", err)
	}
}

// IsDefault reports the default Store: the name tariboy or the default source,
// the same rule the UI applies.
func IsDefault(store storeproto.Registration, source string) bool {
	return store.Name == DefaultStoreName || store.Source == source || store.Source == DefaultStoreSource
}

// MarkRemoved records that the user removed the default Store, so the daemon
// never registers it again by itself. Other Stores leave the key unchanged.
func MarkRemoved(db *storedb.Store, removed storeproto.Registration, source string) error {
	if !IsDefault(removed, source) {
		return nil
	}
	return db.ConfigSet(ConfigKey, StateRemoved)
}

// withToolHint prefixes err with the install hint of tool when tool is
// missing on the daemon PATH, the likely cause of the failure.
func withToolHint(err error, tool string) error {
	if t, missing := toolcheck.Missing(tool); missing {
		return &hintError{msg: t.Name + " is missing: " + t.Install, err: err}
	}
	return err
}

type hintError struct {
	msg string
	err error
}

func (e *hintError) Error() string { return e.msg + "; " + e.err.Error() }
func (e *hintError) Unwrap() error { return e.err }
