package moduleapi

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// ErrHandoverRestarted is returned by Handover.Rows for a page after the first
// one when the rowid cursor may no longer mean the same row: the database was
// compacted since the pass began, or no pass of the table began in this
// process. The module reads the table again from the first page.
var ErrHandoverRestarted = errors.New("handover restarted")

// Handover reads the legacy tables a module takes over.
type Handover interface {
	// Rows returns at most limit rows of the table after the rowid after. A
	// first page (after 0) begins a pass of the table; a later page fails
	// with ErrHandoverRestarted unless it belongs to an unbroken pass.
	Rows(table string, after int64, limit int) (store.HandoverPage, error)
	// Sequence returns the table's AUTOINCREMENT counter.
	Sequence(table string) (int64, error)
	// Done reports whether the table was handed over.
	Done(table string) (bool, error)
	// MarkDone records that module took the table over; a repeat is a no-op.
	MarkDone(table, module string) error
}

// storeHandover reads the daemon database. passes holds, per table, the
// compaction generation at the first page of the table's current pass; it
// lives in memory, so a daemon restart forgets every pass.
type storeHandover struct {
	db    *sql.DB
	clock func() time.Time
	gen   func() uint64

	mu     sync.Mutex
	passes map[string]uint64
}

// NewStoreHandover returns the Handover over the daemon database. A nil clock
// means time.Now.
func NewStoreHandover(db *sql.DB, clock func() time.Time) Handover {
	return newStoreHandover(db, clock, store.CompactionGeneration)
}

// newStoreHandover is NewStoreHandover with the source of the compaction
// generation.
func newStoreHandover(db *sql.DB, clock func() time.Time, gen func() uint64) *storeHandover {
	if clock == nil {
		clock = time.Now
	}
	return &storeHandover{db: db, clock: clock, gen: gen, passes: map[string]uint64{}}
}

// Rows reads a page. VACUUM may renumber the rowids of a table without an
// INTEGER PRIMARY KEY, so a cursor of one pass is trusted only while the
// compaction generation stays the one of the pass's first page: before the
// query and after it.
func (h *storeHandover) Rows(table string, after int64, limit int) (store.HandoverPage, error) {
	gen := h.gen()
	if after == 0 {
		h.mu.Lock()
		h.passes[table] = gen
		h.mu.Unlock()
		return store.HandoverRows(h.db, table, after, limit)
	}
	h.mu.Lock()
	start, ok := h.passes[table]
	h.mu.Unlock()
	if !ok || start != gen {
		return store.HandoverPage{}, ErrHandoverRestarted
	}
	page, err := store.HandoverRows(h.db, table, after, limit)
	if err != nil {
		return store.HandoverPage{}, err
	}
	if h.gen() != gen {
		return store.HandoverPage{}, ErrHandoverRestarted
	}
	return page, nil
}

func (h *storeHandover) Sequence(table string) (int64, error) {
	return store.HandoverSequence(h.db, table)
}

func (h *storeHandover) Done(table string) (bool, error) { return store.HandoverDone(h.db, table) }

func (h *storeHandover) MarkDone(table, module string) error {
	return store.MarkHandoverDone(h.db, table, module, h.clock())
}

// handoverAllowed checks both lists. New tables also require a bundled
// identity, which only the host can grant.
func (a *API) handoverAllowed(w http.ResponseWriter, table string, id plugins.Identity) bool {
	if slices.Contains(id.LegacyTables, table) && slices.Contains(store.LegacyModuleTables[id.Name], table) &&
		(id.Bundled || !store.StrictHandover(table)) {
		return true
	}
	api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" may not take over table "+table)
	return false
}

// Database errors can contain source data. WriteError logs its input in full.
func (a *API) handoverError(w http.ResponseWriter, table, module string, err error) {
	if store.StrictHandover(table) {
		err = errors.New("handover failed for table " + table)
	}
	api.WriteError(w, a.cfg.Log, "module "+module+" handover", err)
}

// getHandover is GET handover/{table}: a page of rows after
// the rowid after, or no rows and done after the module marked the table
// done.
func (a *API) getHandover(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Handover == nil {
		unavailable(w, "handover")
		return
	}
	table := r.PathValue("table")
	if !a.handoverAllowed(w, table, id) {
		return
	}
	q := r.URL.Query()
	after, ok := cursorParam(w, q.Get("after"))
	if !ok {
		return
	}
	limit, ok := intParam(w, q.Get("limit"), "limit", modproto.HandoverDefaultLimit, 1, modproto.HandoverMaxLimit)
	if !ok {
		return
	}
	includeSequence, ok := intParam(w, q.Get("include_sequence"), "include_sequence", 0, 0, 1)
	if !ok {
		return
	}
	done, err := a.cfg.Handover.Done(table)
	if err != nil {
		a.handoverError(w, table, id.Name, err)
		return
	}
	if done {
		api.WriteOK(w, modproto.HandoverResponse{Rows: []map[string]any{}, Done: true})
		return
	}
	resp, err := a.readHandoverPage(table, after, limit, includeSequence == 1)
	if errors.Is(err, ErrHandoverRestarted) {
		api.WriteErr(w, http.StatusConflict, modproto.CodeHandoverRestarted,
			"table "+table+" changed its row order since the first page; read it again from the first page")
		return
	}
	if err != nil {
		a.handoverError(w, table, id.Name, err)
		return
	}
	api.WriteOK(w, resp)
}

func (a *API) readHandoverPage(table string, after int64, limit int, includeSequence bool) (modproto.HandoverResponse, error) {
	var resp modproto.HandoverResponse
	if after == 0 && includeSequence {
		seq, err := a.cfg.Handover.Sequence(table)
		if err != nil {
			return resp, err
		}
		resp.Sequence = &seq
	}
	page, err := a.cfg.Handover.Rows(table, after, limit)
	if err != nil {
		return modproto.HandoverResponse{}, err
	}
	if page.Rows == nil {
		page.Rows = []map[string]any{}
	}
	resp.Rows, resp.Next, resp.More = page.Rows, page.Next, page.More
	return resp, nil
}

// postHandoverDone is POST handover/{table}/done. It is idempotent.
func (a *API) postHandoverDone(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Handover == nil {
		unavailable(w, "handover")
		return
	}
	table := r.PathValue("table")
	if !a.handoverAllowed(w, table, id) {
		return
	}
	if err := a.cfg.Handover.MarkDone(table, id.Name); err != nil {
		a.handoverError(w, table, id.Name, err)
		return
	}
	api.WriteOK(w, modproto.HandoverResponse{Rows: []map[string]any{}, Done: true})
}
