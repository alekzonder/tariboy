package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"testing"
)

const (
	project = "github.com/alekzonder/tariboy"
	bundled = project + "/internal/bundled"
	core    = project + "/internal/core"
	sdk     = project + "/sdk/modkit"
)

func TestDependencyPath(t *testing.T) {
	t.Parallel()
	g := dependencyGraph{
		sdk:      {core + "x", "detour", "helper"},
		"detour": {"helper"},
		"helper": {core + "/store"},
	}
	want := []string{sdk, "helper", core + "/store"}
	if got := dependencyPath(g, sdk, core); !slices.Equal(got, want) {
		t.Errorf("path = %v, want %v", got, want)
	}
	if got := dependencyPath(g, sdk, core+"/storex"); got != nil {
		t.Errorf("unexpected path %v", got)
	}
}

func TestDependencyInput(t *testing.T) {
	t.Parallel()
	g, err := readDependencies(strings.NewReader(`
		{"ImportPath":"a","Imports":["c","b"],"TestImports":["test"],"XTestImports":["xtest"]}
		{"ImportPath":"b"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(g) != 2 || !slices.Equal(g["a"], []string{"b", "c"}) || len(g["b"]) != 0 {
		t.Fatalf("unexpected production graph %v", g)
	}
	if err := requireRoots(g, []string{"a", "missing"}); err == nil {
		t.Error("accepted a missing root")
	}
	if _, err := readDependencies(strings.NewReader(`{"ImportPath":"a"}{`)); err == nil {
		t.Error("accepted truncated JSON")
	}
}

type dependencyGraph map[string][]string

func readDependencies(r io.Reader) (dependencyGraph, error) {
	g := dependencyGraph{}
	dec := json.NewDecoder(r)
	for {
		var pkg struct {
			ImportPath string
			Imports    []string
		}
		err := dec.Decode(&pkg)
		if err == io.EOF {
			return g, nil
		}
		if err != nil {
			return nil, err
		}
		if pkg.ImportPath == "" {
			return nil, fmt.Errorf("missing ImportPath at offset %d", dec.InputOffset())
		}
		slices.Sort(pkg.Imports)
		g[pkg.ImportPath] = pkg.Imports
	}
}

func requireRoots(g dependencyGraph, roots []string) error {
	for _, root := range roots {
		if _, ok := g[root]; !ok {
			return fmt.Errorf("go list missed %s", root)
		}
	}
	return nil
}

func inTree(pkg, root string) bool {
	return pkg == root || strings.HasPrefix(pkg, root+"/")
}

// dependencyPath finds the shortest import chain into a package tree.
func dependencyPath(g dependencyGraph, from, to string) []string {
	parent := map[string]string{from: ""}
	queue := []string{from}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if inTree(pkg, to) {
			var path []string
			for ; pkg != ""; pkg = parent[pkg] {
				path = append(path, pkg)
			}
			slices.Reverse(path)
			return path
		}
		for _, dep := range g[pkg] {
			if _, seen := parent[dep]; !seen {
				parent[dep] = pkg
				queue = append(queue, dep)
			}
		}
	}
	return nil
}

func TestBoundaryEdges(t *testing.T) {
	t.Parallel()
	const registry = core + "/registry"
	const cli = project + "/internal/cli"
	const kit = project + "/libs/imagekit"
	g := dependencyGraph{
		registry:           {project + "/sdk/apischema"},
		cli:                {core + "/dispatch", registry, core + "x", core + "/client"},
		core + "/commands": {core + "/client", kit},
		kit:                {kit + "/archive"},
		sdk:                {core + "/store"},
	}
	want := []string{
		cli + "\t" + core + "/dispatch\t8",
		core + "/commands\t" + core + "/client\t8",
	}
	if got := boundaryEdges(g); !slices.Equal(got, want) {
		t.Fatalf("edges = %v, want %v", got, want)
	}
	g[cli] = []string{core + "/store"}
	err := compareEdges(boundaryEdges(g), want)
	if err == nil || !strings.Contains(err.Error(), "new") || !strings.Contains(err.Error(), "stale") {
		t.Errorf("replaced import: %v", err)
	}
}

func clientPackage(pkg string) bool {
	for _, root := range []string{
		"cmd/tariboy", "cmd/tariboy-mail", "cmd/tariboy-scripts", "cmd/tariboy-tasks",
		"internal/cli", "internal/assessmentcli", "internal/compose", "internal/mailcli",
		"internal/regclient", "internal/scriptcli", "internal/modules/tasks/taskcli",
		"internal/core/client", "internal/core/daemonctl", "internal/core/selfupdate", "internal/core/composecmd",
	} {
		if inTree(pkg, project+"/"+root) {
			return true
		}
	}
	return false
}

func serverPackage(pkg string) bool {
	return pkg == project+"/cmd/tariboyd" || inTree(pkg, core) && !clientPackage(pkg) && !inTree(pkg, core+"/registry")
}

func boundaryEdges(g dependencyGraph) []string {
	var edges []string
	for from, imports := range g {
		if !inTree(from, project) {
			continue
		}
		for _, to := range imports {
			if clientPackage(from) && serverPackage(to) || serverPackage(from) && clientPackage(to) {
				edges = append(edges, from+"\t"+to+"\t8")
			}
		}
	}
	slices.Sort(edges)
	return edges
}

func compareEdges(got, want []string) error {
	var diff []string
	for _, row := range got {
		if !slices.Contains(want, row) {
			diff = append(diff, "new import: "+row)
		}
	}
	for i, row := range want {
		if !slices.Contains(got, row) || slices.Contains(want[:i], row) {
			diff = append(diff, "stale entry: "+row)
		}
	}
	if len(diff) > 0 {
		return fmt.Errorf("direct dependencies (from, to, removal stage):\n%s", strings.Join(diff, "\n"))
	}
	return nil
}

func goList(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("%s: %v\n%s", cmd, err, &stderr)
	}
	return out
}

func TestCoreDependencyBoundaries(t *testing.T) {
	t.Parallel()
	mains := strings.Fields(string(goList(t, "../..", "-f", `{{if eq .Name "main"}}{{.ImportPath}}{{end}}`, "./cmd/...")))
	// Keep the shipped module roots in sync with TestModuleDoesNotLinkTheDaemon.
	for _, name := range []string{
		"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim", "tariboy-scripts", "tariboy-tasks", "tariboy-store",
		"tariboy-module-assessments", "tariboy-module-compose", "tariboy-module-groups", "tariboy-module-scheduler", "tariboy-module-scripts",
		"tariboy-module-stores", "tariboy-module-tasks", "tariboy-plugin-telegram",
	} {
		if !slices.Contains(mains, project+"/cmd/"+name) {
			t.Fatalf("missing executable cmd/%s", name)
		}
	}
	patterns := []string{"./cmd/...", "./internal/..."}
	roots := strings.Fields(string(goList(t, "../..", patterns...)))
	data := goList(t, "../..", append([]string{"-deps", "-json"}, patterns...)...)
	g, err := readDependencies(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := requireRoots(g, append(append(roots, mains...), bundled, sdk, core+"/daemon", core+"/registry", core+"/dispatch")); err != nil {
		t.Fatal(err)
	}

	const modules = project + "/internal/modules"
	const telegram = project + "/internal/telegramplugin"
	for _, from := range slices.Sorted(maps.Keys(g)) {
		if inTree(from, project+"/tbox") {
			t.Errorf("root module depends on %s", from)
		}
		var forbidden []string
		switch {
		case inTree(from, sdk), inTree(from, modules), inTree(from, telegram),
			slices.Contains(mains, from) && (strings.HasPrefix(path.Base(from), "tariboy-module-") || strings.HasPrefix(path.Base(from), "tariboy-plugin-")):
			forbidden = []string{core, bundled}
		case inTree(from, core), from == project+"/cmd/tariboyd":
			forbidden = []string{modules, telegram}
			checkProtocolImports(t, from, g[from])
		case inTree(from, bundled):
			forbidden = []string{core, modules, telegram}
		}
		for _, to := range forbidden {
			if chain := dependencyPath(g, from, to); chain != nil {
				t.Errorf("forbidden dependency: %s", strings.Join(chain, " -> "))
			}
		}
	}

	const baseline = "testdata/core-dependencies.tsv"
	got := boundaryEdges(g)
	data, err = os.ReadFile(baseline)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(got, "\n"))
	}
	var want []string
	for row := range strings.Lines(string(data)) {
		want = append(want, strings.TrimSuffix(row, "\n"))
	}
	if err := compareEdges(got, want); err != nil {
		t.Errorf("%s: %v", baseline, err)
	}
}

// The host and gateway use the bundled bindings for provider-specific calls.
func checkProtocolImports(t *testing.T, from string, imports []string) {
	t.Helper()
	for _, dep := range imports {
		switch dep {
		case project + "/internal/taskproto", project + "/internal/telegramproto", project + "/internal/scriptproto":
			t.Errorf("%s directly imports %s", from, dep)
		case project + "/internal/storeproto":
			if from != core+"/daemon" && from != core+"/onboarding" && from != core+"/storesource" {
				t.Errorf("%s directly imports %s", from, dep)
			}
		}
	}
}

func TestImagekitDependencies(t *testing.T) {
	t.Parallel()
	const kit = project + "/libs/imagekit"
	deps := strings.Fields(string(goList(t, "../../libs/imagekit", "-deps", "./...")))
	if !slices.Contains(deps, kit) {
		t.Fatal("go list missed imagekit")
	}
	for _, dep := range deps {
		if inTree(dep, project) && !inTree(dep, kit) {
			t.Errorf("imagekit depends on %s", dep)
		}
	}
}

func TestSDKDependencies(t *testing.T) {
	t.Setenv("GOWORK", "off")
	const root = project + "/sdk"
	deps := strings.Split(string(goList(t, "../../sdk", "-deps", "-test", "./...")), "\n")
	for _, pkg := range []string{"modkit", "protocol", "apischema", "migrate"} {
		if !slices.Contains(deps, root+"/"+pkg) {
			t.Errorf("go list missed sdk/%s", pkg)
		}
	}
	for _, dep := range deps {
		if inTree(dep, project) && !inTree(dep, root) {
			t.Errorf("SDK depends on %s", dep)
		}
	}
}
