package plugins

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
// The sweep runs before the bundled modules are installed (EnsureBundled in
// the daemon's runtime start), so a bundled module that has no record yet is
// ownerless here. No bundled module holds such data today. A module that
// stops being embedded and ships as a bundled process instead (the tasks
// module is meant to) would lose its mail addresses, its queue letters and
// its AI limits on its first start, unless the sweep moves after the bundled
// install or exempts the bundled names. Exempting the bundled names as they
// are would also keep the data of a bundled module the operator removed,
// whose tombstone is not a record.
func (h *Host) SweepOwnerless(owners []string, remove func(module string)) []string {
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
		remove(owner)
		gone = append(gone, owner)
	}
	return gone
}
