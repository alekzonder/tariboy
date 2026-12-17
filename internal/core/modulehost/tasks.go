package modulehost

import "path/filepath"

// RegisterProviderPrograms publishes only verified, announced providers
// before reattachment. Ordinary modules register when they start serving.
func (h *Host) RegisterProviderPrograms() {
	verified := h.AgentPrograms()
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	for name := range h.supervised {
		rp := h.serving[name]
		if rp == nil {
			continue
		}
		m := rp.manifest
		dir := h.versionDir(name, m.Version)
		for _, bin := range m.AgentBins {
			if verified[bin.Name] == filepath.Join(dir, bin.Exec) {
				rp.programs = h.registerPrograms(m, dir)
				break
			}
		}
	}
}
