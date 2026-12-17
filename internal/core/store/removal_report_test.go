package store

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// Internal metadata cascades with the agent but is never reported or archived.
var internalCascades = map[string]string{"agent_identities": "agents"}

// TestRemovalReportNamesEveryAgentTable proves each removal mode names every
// registry table and every public cascade exactly once, either
// as deleted or as kept. A Legacy table is the module's to name (see
// TestRemovalReportLeavesLegacyTablesToTheirModule).
func TestRemovalReportNamesEveryAgentTable(t *testing.T) {
	t.Parallel()
	for _, mode := range []RemoveMode{RemoveModeRemove, RemoveModeKeep, RemoveModePurge} {
		deleted, kept := RemovalReport(mode, nil)
		all := append(slices.Clone(deleted), kept...)
		for _, item := range all {
			name, _, _ := strings.Cut(item, " ")
			if _, internal := internalCascades[name]; internal || name == "module_agent_references" || name == "module_agent_reference_versions" {
				t.Errorf("%s: report names internal table %s: %v / %v", mode, name, deleted, kept)
			}
		}
		for _, at := range AgentTables {
			if legacyReportTable(at.Name) {
				continue
			}
			n := 0
			for _, item := range all {
				if item == at.Name || strings.HasPrefix(item, at.Name+" ") {
					n++
				}
			}
			want := 1
			if at.DeleteWhere != "" && mode != RemoveModeKeep {
				want = 2 // a partly deleted table is named in both lists
			}
			if n != want {
				t.Errorf("%s: table %s named %d times in %v / %v, want %d", mode, at.Name, n, deleted, kept, want)
			}
		}
		for child := range CascadeParent {
			if legacyReportTable(child) {
				continue
			}
			if slices.Contains(deleted, child) == slices.Contains(kept, child) {
				t.Errorf("%s: cascade table %s must be in exactly one list: %v / %v", mode, child, deleted, kept)
			}
		}
	}
}

func TestRemovalReportRemoveMode(t *testing.T) {
	t.Parallel()
	deleted, kept := RemovalReport(RemoveModeRemove, nil)
	for _, want := range []string{"agents", "secrets", "agent_budgets", "budgets", "schedules",
		"retention_policies", "mail (inbox)", "image/", "bin/", "workdir/"} {
		if !slices.Contains(deleted, want) {
			t.Errorf("remove deleted = %v, missing %s", deleted, want)
		}
	}
	for _, want := range []string{"iterations", "iteration_tags", "ai_requests", "mail (sent)", "iterations/",
		"CONTEXT.md", "audit.jsonl", "assessments"} {
		if !slices.Contains(kept, want) {
			t.Errorf("remove kept = %v, missing %s", kept, want)
		}
	}
}

func TestRemovalReportKeepAndPurgeModes(t *testing.T) {
	t.Parallel()
	deleted, kept := RemovalReport(RemoveModeKeep, nil)
	if !slices.Equal(deleted, []string{"image/", "bin/", "workdir/"}) {
		t.Errorf("keep deleted = %v", deleted)
	}
	if !slices.Contains(kept, "agents (enabled=false)") || !slices.Contains(kept, "mail") {
		t.Errorf("keep kept = %v", kept)
	}
	deleted, kept = RemovalReport(RemoveModePurge, nil)
	if !slices.Contains(deleted, "agent directory") || !slices.Contains(deleted, "iterations") {
		t.Errorf("purge deleted = %v", deleted)
	}
	if !slices.Equal(kept, []string{"mail (sent)", "assessments"}) {
		t.Errorf("purge kept = %v", kept)
	}
}

// legacyReportTable reports whether table is a Legacy registry table or
// cascades from one.
func legacyReportTable(table string) bool {
	for _, at := range AgentTables {
		if at.Legacy && (at.Name == table || CascadeParent[table] == at.Name) {
			return true
		}
	}
	return false
}

// TestRemovalReportLeavesLegacyTablesToTheirModule: the rows of a Legacy
// table belong to a module, whose agent_data names (the same names for the
// scripts module) the report appends; the core names none of them, so no
// name appears twice.
func TestRemovalReportLeavesLegacyTablesToTheirModule(t *testing.T) {
	t.Parallel()
	for _, mode := range []RemoveMode{RemoveModeRemove, RemoveModeKeep, RemoveModePurge} {
		deleted, kept := RemovalReport(mode, nil)
		for _, item := range append(slices.Clone(deleted), kept...) {
			name, _, _ := strings.Cut(item, " ")
			if legacyReportTable(name) {
				t.Errorf("%s: report names legacy table %s: %v / %v", mode, name, deleted, kept)
			}
		}
	}
	for _, name := range []string{"scripts", "script_runs", "script_result_outbox"} {
		if !legacyReportTable(name) {
			t.Errorf("%s is not a legacy table", name)
		}
	}
}

// TestRemovalReportAppendsModuleData: the agent_data names of modules follow
// the core names, which keep their order: in module-name order, each
// module's names in manifest order; deleted by remove and purge, kept by keep.
func TestRemovalReportAppendsModuleData(t *testing.T) {
	t.Parallel()
	modules := []ModuleData{
		{Module: "zeta", Names: []string{"z-two", "z-one"}},
		{Module: "alpha", Names: []string{"a-one"}},
		{Module: "tasks", Names: []string{"task_agent_goals"}},
	}
	for _, mode := range []RemoveMode{RemoveModeRemove, RemoveModeKeep, RemoveModePurge} {
		coreDeleted, coreKept := RemovalReport(mode, nil)
		if slices.Contains(coreDeleted, "task_agent_goals") || slices.Contains(coreKept, "task_agent_goals") {
			t.Errorf("%s: core-only report includes Tasks data", mode)
		}
		deleted, kept := RemovalReport(mode, modules)
		wantDeleted, wantKept := coreDeleted, append(slices.Clone(coreKept), "a-one", "task_agent_goals", "z-two", "z-one")
		if mode != RemoveModeKeep {
			wantDeleted, wantKept = append(slices.Clone(coreDeleted), "a-one", "task_agent_goals", "z-two", "z-one"), coreKept
		}
		if !slices.Equal(deleted, wantDeleted) || !slices.Equal(kept, wantKept) {
			t.Errorf("%s: report = %v / %v, want %v / %v", mode, deleted, kept, wantDeleted, wantKept)
		}
	}
}

// TestCascadeParentMatchesSchema accounts for all ON DELETE CASCADE
// foreign keys to registry tables, both public and internal.
func TestCascadeParentMatchesSchema(t *testing.T) {
	t.Parallel()
	s := open(t)
	registered := map[string]bool{}
	for _, at := range AgentTables {
		registered[at.Name] = true
	}
	want := maps.Clone(CascadeParent)
	for child, parent := range internalCascades {
		if _, public := CascadeParent[child]; public || registered[child] {
			t.Errorf("internal cascade %s is also public", child)
		}
		for module, tables := range LegacyModuleTables {
			if slices.Contains(tables, child) {
				t.Errorf("internal cascade %s is a legacy table of %s", child, module)
			}
		}
		want[child] = parent
	}
	rows, err := s.DB.Query(`SELECT m.name, f."table" FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f.on_delete = 'CASCADE'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			t.Fatal(err)
		}
		if registered[parent] {
			if previous, duplicate := got[child]; duplicate {
				t.Errorf("%s has multiple cascades from registry tables %s and %s", child, previous, parent)
			}
			got[child] = parent
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("registry cascades = %v, want %v", got, want)
	}
}
