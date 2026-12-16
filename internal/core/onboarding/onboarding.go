// Package onboarding keeps first-run host settings and the default Store
// marker in the core. Compose owns the setup routine and its status.
package onboarding

import (
	"context"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/internal/core/image"
	storedb "github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	DefaultStoreName   = modproto.DefaultStoreName
	DefaultStoreSource = modproto.DefaultStoreSource
	StarterImage       = modproto.StarterImage
	ConfigKey          = "onboarding.default_store"
	StateRegistered    = "registered"
	StateFailed        = "failed"
	StateRemoved       = "removed"
)

// Catalog supplies Store setup and a lightweight registration read for status.
type Catalog interface {
	List(ctx context.Context) ([]storeproto.Registration, error)
	Add(ctx context.Context, name, source, ref string) (storeproto.Registration, error)
	Registrations(ctx context.Context) ([]storeproto.Registration, error)
}

// Host supplies setup callbacks for the lifetime of a daemon.
type Host struct {
	DB      *storedb.Store
	Catalog Catalog
	Images  *image.Store
	// Build builds a Store image selector through the operator build path.
	Build func(ctx context.Context, selector string) error
	// Source is the default Store source; tests point it at a directory.
	Source string
	// Off skips automatic setup. Compose can still request registration.
	Off bool
	// CatalogStartupWait is nonzero only when the host expects a verified
	// Stores provider to start. Only automatic setup waits for readiness.
	CatalogStartupWait time.Duration
	Log                *slog.Logger
}

// DefaultSource resolves the host's default Store.
func (s *Host) DefaultSource() string {
	if s.Source == "" {
		return DefaultStoreSource
	}
	return s.Source
}

// SetupRegistrations preserves the original first-run marker for a Store
// already present when setup starts. Status reads bypass this step. Compose
// selects the Store to use from the catalog's ordered results.
func (s *Host) SetupRegistrations(ctx context.Context) ([]storeproto.Registration, error) {
	rows, err := s.Catalog.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if !IsDefault(r, s.DefaultSource()) {
			continue
		}
		key, _, err := s.DB.ConfigGet(ConfigKey)
		if err != nil {
			return nil, err
		}
		if key == "" && !s.recordSetup(StateRegistered) {
			// Removal won the conditional update. Do not start a build from stale rows.
			return nil, nil
		}
		break
	}
	return rows, nil
}

// RegisterDefault attempts one registration after setup found no matching
// Store. A removal before the call or during it returns false.
func (s *Host) RegisterDefault(ctx context.Context) (storeproto.Registration, bool, error) {
	key, _, err := s.DB.ConfigGet(ConfigKey)
	if err != nil || key == StateRemoved {
		return storeproto.Registration{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return storeproto.Registration{}, false, err
	}
	added, err := s.Catalog.Add(ctx, DefaultStoreName, s.DefaultSource(), "")
	if err != nil {
		s.recordSetup(StateFailed)
		return storeproto.Registration{}, false, err
	}
	if !s.recordSetup(StateRegistered) {
		return storeproto.Registration{}, false, nil
	}
	return added, true, nil
}

// recordSetup returns false if removal superseded this result. Serialize
// just the conditional write with MarkRemoved, never the catalog calls.
func (s *Host) recordSetup(value string) bool {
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

func (s *Host) warn(msg string, err error) {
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
