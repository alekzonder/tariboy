package moduleapi

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ErrHandoverRestarted means the rowid cursor cannot be trusted. The
// module must discard the pass and start again from the first page.
var ErrHandoverRestarted = errors.New("handover restarted")

// Handover reads the legacy tables a module takes over.
type Handover interface {
	// Page starts a pass at after=0, optionally reading the allocation
	// counter. Strict tables can return ErrHandoverRestarted on any page.
	Page(table string, after int64, limit int, includeSequence bool) (modproto.HandoverResponse, error)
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
	state func() (uint64, int)

	mu     sync.Mutex
	passes map[string]uint64
}

// NewStoreHandover returns the Handover over the daemon database. A nil clock
// means time.Now.
func NewStoreHandover(db *sql.DB, clock func() time.Time) Handover {
	return newStoreHandover(db, clock, store.CompactionState)
}

// newStoreHandover is NewStoreHandover with the source of the compaction
// state.
func newStoreHandover(db *sql.DB, clock func() time.Time, state func() (uint64, int)) *storeHandover {
	if clock == nil {
		clock = time.Now
	}
	return &storeHandover{db: db, clock: clock, state: state, passes: map[string]uint64{}}
}

// Page guards the entire strict read, including the optional sequence.
// A pass is sequential per table. Invalidate the old cursor before trying
// a new first page, and publish its replacement only after a stable read.
func (h *storeHandover) Page(table string, after int64, limit int, includeSequence bool) (modproto.HandoverResponse, error) {
	strict := store.StrictHandover(table)
	if after == 0 && !strict {
		return h.readPage(table, after, limit, includeSequence)
	}
	h.mu.Lock()
	start, ok := h.passes[table]
	if after == 0 {
		delete(h.passes, table)
	}
	h.mu.Unlock()
	gen, active := h.state()
	if (strict && active != 0) || (after != 0 && (!ok || start != gen)) {
		return modproto.HandoverResponse{}, ErrHandoverRestarted
	}
	resp, err := h.readPage(table, after, limit, includeSequence)
	if err != nil && !strict {
		return modproto.HandoverResponse{}, err
	}
	if end, active := h.state(); end != gen || (strict && active != 0) {
		return modproto.HandoverResponse{}, ErrHandoverRestarted
	}
	if after == 0 && err == nil {
		h.recordPass(table, gen)
	}
	return resp, err
}

func (h *storeHandover) recordPass(table string, gen uint64) {
	h.mu.Lock()
	h.passes[table] = gen
	h.mu.Unlock()
}

func (h *storeHandover) readPage(table string, after int64, limit int, includeSequence bool) (modproto.HandoverResponse, error) {
	var resp modproto.HandoverResponse
	if after == 0 && includeSequence {
		seq, err := store.HandoverSequence(h.db, table)
		if err != nil {
			return resp, err
		}
		resp.Sequence = &seq
	}
	// Scripts always accepts the first page and records its generation
	// once, after reading the optional counter and before reading rows.
	if after == 0 && !store.StrictHandover(table) {
		gen, _ := h.state()
		h.recordPass(table, gen)
	}
	page, err := store.HandoverRows(h.db, table, after, limit)
	if err != nil {
		return modproto.HandoverResponse{}, err
	}
	if page.Rows == nil {
		page.Rows = []map[string]any{}
	}
	resp.Rows, resp.Next, resp.More = page.Rows, page.Next, page.More
	return resp, nil
}

func (h *storeHandover) Done(table string) (bool, error) { return store.HandoverDone(h.db, table) }

func (h *storeHandover) MarkDone(table, module string) error {
	return store.MarkHandoverDone(h.db, table, module, h.clock())
}

// handoverAllowed checks both lists. New tables also require a bundled
// identity, which only the host can grant.
func (a *API) handoverAllowed(w http.ResponseWriter, table string, id modulehost.Identity) bool {
	if slices.Contains(id.LegacyTables, table) && slices.Contains(store.LegacyModuleTables[id.Name], table) &&
		(table != "scheduler_handover" || id.TrustedModule()) &&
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
func (a *API) getHandover(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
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
	resp, err := a.cfg.Handover.Page(table, after, limit, includeSequence == 1)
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

// postHandoverDone is POST handover/{table}/done. It is idempotent.
func (a *API) postHandoverDone(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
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
