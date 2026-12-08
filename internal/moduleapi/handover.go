package moduleapi

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// Handover reads the legacy tables a module takes over.
type Handover interface {
	// Rows returns every row of the table.
	Rows(table string) ([]map[string]any, error)
	// Done reports whether the table was handed over.
	Done(table string) (bool, error)
	// MarkDone records that module took the table over; a repeat is a no-op.
	MarkDone(table, module string) error
}

type storeHandover struct {
	db    *sql.DB
	clock func() time.Time
}

// NewStoreHandover returns the Handover over the daemon database. A nil clock
// means time.Now.
func NewStoreHandover(db *sql.DB, clock func() time.Time) Handover {
	if clock == nil {
		clock = time.Now
	}
	return storeHandover{db: db, clock: clock}
}

func (h storeHandover) Rows(table string) ([]map[string]any, error) {
	return store.HandoverRows(h.db, table)
}

func (h storeHandover) Done(table string) (bool, error) { return store.HandoverDone(h.db, table) }

func (h storeHandover) MarkDone(table, module string) error {
	return store.MarkHandoverDone(h.db, table, module, h.clock())
}

// handoverAllowed answers 403 unless the table is both in the module's
// manifest and in the core's list of tables the module may take over.
func (a *API) handoverAllowed(w http.ResponseWriter, table string, id plugins.Identity) bool {
	if slices.Contains(id.LegacyTables, table) && slices.Contains(store.LegacyModuleTables[id.Name], table) {
		return true
	}
	api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" may not take over table "+table)
	return false
}

// getHandover is GET handover/{table}: every row once, or no rows and done
// after the module marked the table done.
func (a *API) getHandover(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Handover == nil {
		unavailable(w, "handover")
		return
	}
	table := r.PathValue("table")
	if !a.handoverAllowed(w, table, id) {
		return
	}
	done, err := a.cfg.Handover.Done(table)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" handover", err)
		return
	}
	if done {
		api.WriteOK(w, modproto.HandoverResponse{Rows: []map[string]any{}, Done: true})
		return
	}
	rows, err := a.cfg.Handover.Rows(table)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" handover", err)
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	api.WriteOK(w, modproto.HandoverResponse{Rows: rows})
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
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" handover", err)
		return
	}
	api.WriteOK(w, modproto.HandoverResponse{Rows: []map[string]any{}, Done: true})
}
