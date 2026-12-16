package modulehost

import (
	"path/filepath"
	"testing"
)

// AgentPrograms names the programs of the installed and enabled modules with
// the file of their active version; a disabled or removed module has none,
// and with modules off no module has any.
func TestAgentProgramsOfEnabledModules(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	logPath := filepath.Join(t.TempDir(), "module.log")
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(h.cfg.ModulesDir, "mod", "1.0.0", "bin", "tmod")
	if got := h.AgentPrograms(); len(got) != 1 || got["tmod"] != want {
		t.Fatalf("AgentPrograms = %v, want tmod -> %s", got, want)
	}
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "2.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(h.cfg.ModulesDir, "mod", "2.0.0", "bin", "tmod")
	if got := h.AgentPrograms(); got["tmod"] != want {
		t.Fatalf("after a version switch AgentPrograms = %v, want tmod -> %s", got, want)
	}
	off := moduleHost(t, func(c *HostConfig) { c.Store, c.ModulesDir, c.ModulesOff = h.cfg.Store, h.cfg.ModulesDir, true })
	if got := off.AgentPrograms(); len(got) != 0 {
		t.Fatalf("modules off: AgentPrograms = %v, want none", got)
	}
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	if got := h.AgentPrograms(); len(got) != 0 {
		t.Fatalf("disabled: AgentPrograms = %v, want none", got)
	}
	if _, err := h.Enable("mod"); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove("mod"); err != nil {
		t.Fatal(err)
	}
	if got := h.AgentPrograms(); len(got) != 0 {
		t.Fatalf("removed: AgentPrograms = %v, want none", got)
	}
}
