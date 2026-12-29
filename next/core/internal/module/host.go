// Package module manages installed packages and their private RPC sessions.
package module

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/alekzonder/tariboy/next/core/internal/events"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"go.opentelemetry.io/otel/trace"
)

// PeerAPIVersion identifies the Core API on the private module channel.
const PeerAPIVersion = "1.4.0"

type Info struct {
	Manifest   moduleproto.Manifest `json:"manifest"`
	Enabled    bool                 `json:"enabled"`
	Running    bool                 `json:"running"`
	APIVersion string               `json:"api_version,omitempty"`
}

type PreparedResource struct {
	Key, Name, Directory string
}

type Session struct {
	ResourcesMu sync.Mutex
	Resources   []PreparedResource
	StreamReads atomic.Int32
	progressMu  sync.Mutex
	progress    map[int64]func(moduleproto.Progress) error
	Manifest    moduleproto.Manifest
	Contract    moduleproto.Contract
	Peer        *rpckit.Peer
	Context     context.Context
}

type Hooks struct {
	ProcessPolicy observe.Policy
	Collect       func([]byte, string) error
	Begin         func(context.Context, string) (context.Context, func(error))
	Catalog       func() moduleproto.Permissions
	Registry      func(*Session) *rpckit.Registry
	Connected     func(*Session)
	Purge         func(context.Context, *sql.Tx, string) error
}

type Host struct {
	store         *storage.Store
	bus           *events.Bus
	root, runtime string
	hooks         Hooks
	mu            sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	busy          map[string]bool
	runs          map[string]*run
	installations map[string]*byte
}

type run struct {
	first   trace.SpanContext
	cancel  context.CancelFunc
	done    chan struct{}
	session *Session
	log     output
}

func Open(store *storage.Store, bus *events.Bus, base, runtimeDir string, hooks Hooks) (*Host, error) {
	root := filepath.Join(base, "modules")
	if err := directory(root); err != nil {
		return nil, err
	}
	return &Host{store: store, bus: bus, root: root, runtime: runtimeDir, hooks: hooks, busy: make(map[string]bool), runs: make(map[string]*run), installations: make(map[string]*byte)}, nil
}

func (h *Host) Start(ctx context.Context) error {
	list, err := h.List(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	if h.ctx != nil {
		h.mu.Unlock()
		return errors.New("module host already started")
	}
	h.ctx, h.cancel = context.WithCancel(ctx)
	h.mu.Unlock()
	var started sync.WaitGroup
	for _, info := range list {
		if info.Enabled {
			// Failure of one provider must not prevent startup of the rest.
			started.Go(func() { _ = h.Enable(ctx, info.Manifest.Name) })
		}
	}
	started.Wait()
	return ctx.Err()
}

func (h *Host) Close() {
	h.mu.Lock()
	if h.cancel != nil {
		h.cancel()
	}
	h.mu.Unlock()
	h.wg.Wait()
}

func (h *Host) Ready(name string) *Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runs[name].ready()
}

func (r *run) ready() *Session {
	if r == nil || r.session == nil || r.session.Context.Err() != nil {
		return nil
	}
	select {
	case <-r.session.Peer.Done():
		return nil
	default:
		return r.session
	}
}

func (h *Host) Active() []*Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*Session
	for _, r := range h.runs {
		if s := r.ready(); s != nil {
			out = append(out, s)
		}
	}
	return out
}

func Installed(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var found bool
	return goqu.NewTx("sqlite3", tx).From("modules").Prepared(true).Select(goqu.V(true)).
		Where(goqu.Ex{"name": name}).ScanValContext(ctx, &found)
}

func (h *Host) List(ctx context.Context) ([]Info, error) {
	rows, err := goqu.New("sqlite3", h.store.DB).From("modules").Prepared(true).
		Select("manifest", "enabled").Order(goqu.C("name").Asc()).Executor().QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Info{}
	for rows.Next() {
		var info Info
		var raw []byte
		if err := rows.Scan(&raw, &info.Enabled); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &info.Manifest); err != nil {
			return nil, err
		}
		if p := h.Ready(info.Manifest.Name); p != nil {
			info.Running = true
			info.APIVersion = p.Contract.Version
		}
		list = append(list, info)
	}
	return list, rows.Err()
}

func (h *Host) Inspect(ctx context.Context, name string) (Info, error) {
	list, err := h.List(ctx)
	if err != nil {
		return Info{}, err
	}
	for _, info := range list {
		if info.Manifest.Name == name {
			return info, nil
		}
	}
	return Info{}, sql.ErrNoRows
}

// Reserve one name without holding a lock across SQL, process I/O or callbacks.
func (h *Host) reserve(name string, programs ...moduleproto.Program) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !moduleproto.ValidName(name) {
		return errors.New("invalid module name")
	}
	if h.ctx == nil || h.ctx.Err() != nil {
		return errors.New("module host not running")
	}
	if h.busy[name] {
		return errors.New("module operation in progress")
	}
	for _, p := range programs {
		if h.busy["program:"+p.Name] {
			return errors.New("module program installation in progress")
		}
	}
	for _, p := range programs {
		h.busy["program:"+p.Name] = true
	}
	h.busy[name] = true
	h.wg.Add(1)
	return nil
}

func (h *Host) release(name string, programs ...moduleproto.Program) {
	h.mu.Lock()
	for _, p := range programs {
		delete(h.busy, "program:"+p.Name)
	}
	delete(h.busy, name)
	h.mu.Unlock()
	h.wg.Done()
}

var sqlite = goqu.Dialect("sqlite3")

func setEnabled(name string, enabled bool) *goqu.UpdateDataset {
	return sqlite.Update("modules").Prepared(true).Set(goqu.Record{"enabled": enabled}).Where(goqu.Ex{"name": name})
}

func (h *Host) change(ctx context.Context, name, event string, query exp.SQLExpression) error {
	statement, args, err := query.ToSQL()
	if err != nil {
		return err
	}
	var e events.Event
	err = h.store.Update(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 1 {
			return sql.ErrNoRows
		}
		if event == "purged" {
			if err := h.bus.Forget(ctx, tx, "module:"+name); err != nil {
				return err
			}
			if h.hooks.Purge != nil {
				if err := h.hooks.Purge(ctx, tx, name); err != nil {
					return err
				}
			}
		}
		e, err = h.bus.Append(ctx, tx, "core.module."+event, map[string]string{"name": name})
		return err
	})
	if err == nil {
		h.bus.Notify(e)
	}
	return err
}

func (h *Host) Enable(ctx context.Context, name string) error  { return h.start(ctx, name, false) }
func (h *Host) Restart(ctx context.Context, name string) error { return h.start(ctx, name, true) }

func (h *Host) start(ctx context.Context, name string, restart bool) (err error) {
	ctx, end := h.hooks.begin(ctx, "core.module.start")
	defer func() { end(err) }()
	if err := h.reserve(name); err != nil {
		return err
	}
	defer h.release(name)
	info, err := h.Inspect(ctx, name)
	if err != nil {
		return err
	}
	root, err := h.openRoot(name)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := restoreRemoval(root, info.Manifest); err != nil {
		return err
	}
	if info.Manifest.Binary == "" {
		if _, err := h.verifyPackage(ctx, info.Manifest); err != nil {
			return err
		}
	}
	if info.Manifest.APIs != nil && len(info.Manifest.APIs.Required) > 0 {
		if err := h.checkCycle(ctx, name); err != nil {
			return err
		}
	}
	if !info.Enabled {
		if restart {
			return errors.New("module disabled")
		}
		if err = h.change(ctx, name, "enabled", setEnabled(name, true)); err != nil {
			return err
		}
	} else if info.Running && !restart {
		return nil
	}
	if info.Manifest.Binary == "" {
		return nil
	}
	h.stop(ctx, name)
	life, cancel := context.WithCancel(h.ctx)
	r := &run{first: trace.SpanContextFromContext(ctx), cancel: cancel, done: make(chan struct{})}
	h.mu.Lock()
	h.runs[name] = r
	h.mu.Unlock()
	started := make(chan error, 1)
	h.wg.Go(func() { defer close(r.done); h.supervise(life, r, info.Manifest, started) })
	select {
	case err := <-started:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Host) stop(ctx context.Context, name string) {
	h.mu.Lock()
	r := h.runs[name]
	h.mu.Unlock()
	if r != nil {
		_, end := h.hooks.begin(ctx, "core.module.stop")
		defer end(nil)
		r.cancel()
		<-r.done
	}
}

func (h *Host) Disable(ctx context.Context, name string) error {
	if err := h.reserve(name); err != nil {
		return err
	}
	defer h.release(name)
	if err := h.change(ctx, name, "disabled", setEnabled(name, false)); err != nil {
		return err
	}
	h.stop(ctx, name)
	return nil
}

// A queued uninstall cannot outlive this host. Retire its token on removal.
func (h *Host) PrepareUninstall(ctx context.Context, name string, purge bool) (func(context.Context) error, error) {
	if err := h.reserve(name); err != nil {
		return nil, err
	}
	defer h.release(name)
	if _, err := h.Inspect(ctx, name); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if _, statErr := os.Lstat(filepath.Join(h.root, ".removing-"+name)); statErr != nil {
			return nil, err
		}
	}
	h.mu.Lock()
	token := h.installations[name]
	if token == nil {
		token = new(byte)
		h.installations[name] = token
	}
	h.mu.Unlock()
	return func(ctx context.Context) error { return h.uninstall(ctx, name, purge, token) }, nil
}

func (h *Host) Uninstall(ctx context.Context, name string, purge bool) error {
	return h.uninstall(ctx, name, purge, nil)
}

func (h *Host) uninstall(ctx context.Context, name string, purge bool, expected *byte) error {
	if err := h.reserve(name); err != nil {
		return err
	}
	defer h.release(name)
	h.mu.Lock()
	token := h.installations[name]
	h.mu.Unlock()
	if expected != nil && expected != token {
		return errors.New("installation changed")
	}
	root, err := h.openRoot(name)
	if err != nil {
		return err
	}
	defer root.Close()
	event := "uninstalled"
	dir := filepath.Join(name, "package")
	if purge {
		event = "purged"
		dir = name
	}
	staged := ".removing-" + name
	info, err := h.Inspect(ctx, name)
	if err != nil {
		// A previous uninstall may have committed before cleanup failed.
		if errors.Is(err, sql.ErrNoRows) {
			if _, statErr := root.Lstat(staged); statErr == nil {
				if err := root.RemoveAll(staged); err != nil {
					return err
				}
				h.mu.Lock()
				delete(h.installations, name)
				h.mu.Unlock()
				return nil
			}
		}
		return err
	}
	h.stop(ctx, name)
	if err := restoreRemoval(root, info.Manifest); err != nil {
		return err
	}
	// Keep private data outside the install path until the database commits.
	moveErr := root.Rename(dir, staged)
	if moveErr != nil && !errors.Is(moveErr, os.ErrNotExist) {
		return moveErr
	}
	if err := h.change(ctx, name, event, sqlite.Delete("modules").Prepared(true).Where(goqu.Ex{"name": name})); err != nil {
		if moveErr == nil {
			return errors.Join(err, root.Rename(staged, dir))
		}
		return err
	}
	h.mu.Lock()
	delete(h.runs, name)
	delete(h.installations, name)
	h.mu.Unlock()
	return root.RemoveAll(staged)
}

func (h *Host) openRoot(name string) (*os.Root, error) {
	if err := directory(h.root); err != nil {
		return nil, err
	}
	if err := checkDir(filepath.Join(h.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.OpenRoot(h.root)
}

// A surviving DB row means the rename never committed. Only a purge
// moves the entire module directory. The caller holds the name reservation.
func restoreRemoval(root *os.Root, m moduleproto.Manifest) error {
	staged := ".removing-" + m.Name
	info, err := root.Lstat(staged)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected staged module directory")
	}
	if _, err := root.Lstat(m.Name); errors.Is(err, os.ErrNotExist) {
		return root.Rename(staged, m.Name)
	} else if err != nil {
		return err
	}
	pkg, err := root.OpenRoot(staged)
	if err != nil {
		return err
	}
	defer pkg.Close()
	if _, err := packageContents(pkg, m); err != nil {
		return err
	}
	return root.Rename(staged, filepath.Join(m.Name, "package"))
}

func (h *Host) Logs(ctx context.Context, name string) (string, error) {
	if _, err := h.Inspect(ctx, name); err != nil {
		return "", err
	}
	h.mu.Lock()
	r := h.runs[name]
	h.mu.Unlock()
	if r == nil {
		return "", nil
	}
	return r.log.String(), nil
}
