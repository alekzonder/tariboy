package plugins

import "path/filepath"

func (h *Host) supervisedTasks(name string) bool { return name == "tasks" && h.supervised[name] != nil }

// RetainTasksLinks attaches the links kept by the startup sweep to the
// declaration so it can withdraw them even if no child reaches health.
func (h *Host) RetainTasksLinks(retained map[string]string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	rp := h.serving["tasks"]
	if rp == nil {
		return
	}
	dir := h.versionDir(rp.manifest.Name, rp.manifest.Version)
	for _, bin := range rp.manifest.AgentBins {
		if retained[bin.Name] == filepath.Join(dir, bin.Exec) {
			rp.links = append(rp.links, bin.Name)
		}
	}
}
