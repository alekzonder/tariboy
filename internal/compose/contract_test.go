package compose

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestComposeDoesNotLinkStores(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	const internal = "github.com/alekzonder/tariboy/internal/"
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, internal+"compose") {
		t.Fatal("go list -deps missed internal/compose")
	}
	for _, dep := range deps {
		if dep == internal+"stores" || strings.HasPrefix(dep, internal+"stores/") {
			t.Errorf("internal/compose depends on %s", dep)
		}
	}
}

const goodYAML = `
version: 1
images:
  analyst: { context: ./analyst }
groups:
  research-team:
    lead: scout
    budget: { limit_usd: 50, period: 24h, mode: enforce }
agents:
  scout:
    image: analyst:latest
    group: research-team
    harness:
      type: claude
      model: claude-opus-4-8
      effort: high
    env: { REGION: eu }
    capabilities: [chat]
    budget: { limit_usd: 10 }
  writer:
    image: analyst:latest
    group: research-team
`

func TestLoadTaskQueuesWithPools(t *testing.T) {
	dir := t.TempDir()
	compose := `version: 1
task_queues:
  DEV:
    name: Development
    pools:
      developers: [dev-ng-developer]
      reviewers: [dev-ng-reviewer]
agents:
  dev-ng-developer: {image: basic:latest}
  dev-ng-reviewer: {image: basic:latest}
`
	path := filepath.Join(dir, "tariboy-compose.yaml")
	if err := os.WriteFile(path, []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	f, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := f.TaskQueues["DEV"].Pools["developers"]; len(got) != 1 || got[0] != "dev-ng-developer" {
		t.Fatalf("developers pool = %#v", got)
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestParseAndValidateGood(t *testing.T) {
	f, err := Parse([]byte(goodYAML))
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 || f.Groups["research-team"].Lead != "scout" {
		t.Fatalf("file = %+v", f)
	}
	if f.Agents["scout"].Env["REGION"] != "eu" || f.Agents["scout"].Capabilities[0] != "chat" {
		t.Fatalf("scout = %+v", f.Agents["scout"])
	}
	if h := f.Agents["scout"].Harness; h == nil || h.Type != "claude" || h.Model != "claude-opus-4-8" || h.Effort != "high" {
		t.Fatalf("scout harness = %+v", f.Agents["scout"].Harness)
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("valid file rejected: %v", err)
	}
	mode, err := f.Groups["research-team"].Budget.NormalizedMode()
	if err != nil || mode != "block" {
		t.Fatalf("enforce should normalize to block: %q err=%v", mode, err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*File){
		"bad version":      func(f *File) { f.Version = 2 },
		"bad timeout unit": func(f *File) { a := f.Agents["writer"]; a.Timeout = "60"; f.Agents["writer"] = a },
		"negative timeout": func(f *File) { a := f.Agents["writer"]; a.Timeout = "-5m"; f.Agents["writer"] = a },
		"bad group name":   func(f *File) { f.Groups["Bad Name!"] = f.Groups["research-team"]; delete(f.Groups, "research-team") },
		"lead not member":  func(f *File) { g := f.Groups["research-team"]; g.Lead = "ghost"; f.Groups["research-team"] = g },
		"unknown group":    func(f *File) { a := f.Agents["writer"]; a.Group = "nope"; f.Agents["writer"] = a },
		"bad agent name":   func(f *File) { f.Agents["../evil"] = f.Agents["writer"]; delete(f.Agents, "writer") },
		"agent no image":   func(f *File) { a := f.Agents["writer"]; a.Image = ""; f.Agents["writer"] = a },
		"bad budget mode": func(f *File) {
			g := f.Groups["research-team"]
			g.Budget = &BudgetSpec{LimitUSD: 1, Mode: "wat"}
			f.Groups["research-team"] = g
		},
	}
	for name, mutate := range cases {
		f, _ := Parse([]byte(goodYAML))
		mutate(&f)
		if err := f.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", name)
		}
	}
}

const goodV2YAML = `version: 2
tariboy: {min: 0.110.0, max: 0.120.0}
stores:
  team: {git: https://example.com/store.git, ref: main}
  local: {path: ./store}
workflows:
  development: {store: team, source: development, version: 1.2.0}
  review: {path: ./workflows/review}
images:
  developer: {store: team, source: developer}
  reviewer: {path: ./images/reviewer}
groups:
  dev: {lead: dev-developer}
agents:
  dev-developer: {image: developer:latest, group: dev}
  dev-reviewer: {image: reviewer:latest, group: dev}
task_queues:
  DEV:
    name: Development
    workflow: team/development
    pools: {developers: [dev-developer], reviewers: [dev-reviewer]}
`

func TestVersion2FileIsValid(t *testing.T) {
	t.Parallel()
	f, err := Parse([]byte(goodV2YAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := f.Stores["team"]; got.Git != "https://example.com/store.git" || got.Ref != "main" {
		t.Fatalf("stores.team = %+v", got)
	}
	if got := f.Workflows["development"]; got.Store != "team" || got.Source != "development" || got.Version != "1.2.0" {
		t.Fatalf("workflows.development = %+v", got)
	}
	if got := f.Images["reviewer"].BuildPath(); got != "./images/reviewer" {
		t.Fatalf("reviewer BuildPath = %q", got)
	}
	c, err := f.VersionConstraint()
	if err != nil || c.String() != ">= 0.110.0, <= 0.120.0" {
		t.Fatalf("VersionConstraint = %v, %v", c, err)
	}
}
