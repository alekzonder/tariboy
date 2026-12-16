package plugins

import "path/filepath"

// RetainProviderLinks attaches the links kept by the startup sweep to the
// declaration so it can withdraw them even if no child reaches health.
func (h *Host) RetainProviderLinks(retained map[string]string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	for name := range h.supervised {
		rp := h.serving[name]
		if rp == nil {
			continue
		}
		dir := h.versionDir(rp.manifest.Name, rp.manifest.Version)
		for _, bin := range rp.manifest.AgentBins {
			if retained[bin.Name] == filepath.Join(dir, bin.Exec) {
				rp.links = append(rp.links, bin.Name)
			}
		}
	}
}
