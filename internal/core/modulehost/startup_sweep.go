package modulehost

import "github.com/alekzonder/tariboy/internal/bundled"

// SweepOwnerless calls remove for each of owners, module names that hold data
// in the core, that is neither an installed record (in any state: enabled,
// disabled, stopped) nor an embedded module, and returns those names in the
// order of owners. The tombstone of a removed bundled module is not a record.
// The daemon calls it at start, after the embedded modules are added and
// before any module serves, to drop what a removal left behind when one of
// its steps failed. It reads records, not running state, so it works with
// modules off too.
//
// remove runs with no host lock held. A store that cannot be listed removes
// nothing: the sweep is repeated at the next start.
//
// A provider with durable data must register or install before this sweep.
// Registration cleanup requires a committed explicit removal. A missing record
// alone does not establish that the operator discarded the installation.
func (h *Host) SweepOwnerless(owners []string, remove func(module string) error) []string {
	if len(owners) == 0 || h.cfg.Store == nil {
		return nil
	}
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("ownerless module data not swept: list modules", "err", err)
		return nil
	}
	recorded := make(map[string]bool, len(recs))
	for _, rec := range recs {
		recorded[rec.Name] = true
	}
	var gone []string
	for _, owner := range owners {
		if recorded[owner] || h.isEmbedded(owner) {
			continue
		}
		if h.supervised[owner] != nil && bundled.OwnsRegistrations(owner) && h.checkSupervisedRemoved(owner) != nil {
			continue
		}
		if err := remove(owner); err == nil {
			gone = append(gone, owner)
		}
	}
	return gone
}
