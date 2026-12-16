package commands

import (
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
)

var updateWorkflowsGolden = flag.Bool("update-workflows-golden", false, "rewrite testdata/workflows_responses.golden.json")

// workflowsGoldenVolatile names keys whose values depend on the wall clock.
var workflowsGoldenVolatile = map[string]bool{"built_at": true}

// workflowRichManifest sets every optional key of a Workflowfile.yaml, so an
// inspected manifest carries each optional field of the definition.
const workflowRichManifest = `schema_version: 1
name: rich
workflow_version: 0.1.0
initial_status: plan
requires_secrets: [GH_TOKEN]
env:
  PR_POLL_SECONDS: "60"
limits:
  idle_iterations: 3
  rejected_requests: 5
  script_failures: 3
  unavailable_grace: 5m
watch_spacing: 30s
artifacts:
  - name: plan
    description: The implementation plan, as Markdown.
  - name: pull_request
sources:
  - name: incoming
    script: ./scripts/incoming.sh
    every: 2m
    timeout: 30s
    description: Lists the open pull requests.
statuses:
  - id: plan
    owner: { pool: developers }
    instructions: ./statuses/plan.md
    limits: { idle_iterations: 6 }
    transitions:
      - on: planned
        to: approval
        requires: [plan]
        checks:
          - script: ./scripts/check.sh
            run_as: agent
            timeout: 60s
            description: The plan exists.
  - id: approval
    owner: customer
    transitions:
      - { on: approved, to: review }
      - { on: rejected, to: cancelled }
  - id: review
    owner: script
    watch:
      script: ./scripts/monitor.sh
      every: 60s
      timeout: 60s
      description: Watches the pull request.
    transitions:
      - { on: merged, to: done }
  - id: done
    terminal: true
  - id: cancelled
    terminal: true
    cancelled: true
`

func writeRichWorkflowSource(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"Workflowfile.yaml":   workflowRichManifest,
		"statuses/plan.md":    "plan the work\n",
		"ROLE.md":             "# Rich workflow\n\nPlans and checks the work.\n",
		"scripts/incoming.sh": "#!/bin/sh\nexit 0\n",
		"scripts/check.sh":    "#!/bin/sh\nexit 0\n",
		"scripts/monitor.sh":  "#!/bin/sh\nexit 0\n",
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if filepath.Ext(rel) == ".sh" {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// aliceFixture is a context with the agent alice.
func aliceFixture(t *testing.T) *dispatch.Ctx {
	t.Helper()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	return c
}

// addGoldenSchedule stores one cron schedule for alice at a fixed clock.
func addGoldenSchedule(t *testing.T, c *dispatch.Ctx) {
	t.Helper()
	fakeCalendar(t, c, nil, schedulerproto.Schedule{ID: "sch-alice-20260714100000-m000000001", Agent: "alice", Kind: "cron", Spec: "0 9 * * *", Recipient: "agent:alice", NextFireAt: "2026-07-15T09:00:00.000000000Z", Enabled: true})
}

// Catches a typed workflow or schedule response changing the JSON a client
// sees: the set of keys, their JSON types, and their values must match
// the recorded responses.
func TestWorkflowsResponsesMatchGolden(t *testing.T) {
	t.Parallel()
	c := workflowCtx(t)
	recorder := newGoldenRecorder(t, workflowsGoldenVolatile, c.BaseDir, "$BASE")
	call := func(label, path string, params registry.Params) {
		t.Helper()
		value, err := c.result(t, path, params)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		recorder.record(label, value)
	}
	demo := writeWorkflowSource(t, t.TempDir(), "1.0.0")
	rich := writeRichWorkflowSource(t)
	call("workflow.validate valid", "workflow.validate", registry.Params{"path": demo})
	call("workflow.validate rich", "workflow.validate", registry.Params{"path": rich})
	call("workflow.ls empty", "workflow.ls", registry.Params{})
	call("workflow.build created", "workflow.build", registry.Params{"path": demo})
	call("workflow.build again", "workflow.build", registry.Params{"path": demo})
	call("workflow.build rich", "workflow.build", registry.Params{"path": rich})
	call("workflow.ls", "workflow.ls", registry.Params{})
	call("workflow.inspect demo", "workflow.inspect", registry.Params{"name": "demo", "tag": "latest"})
	call("workflow.inspect rich", "workflow.inspect", registry.Params{"name": "rich", "tag": "0.1.0"})
	call("workflow.rm latest", "workflow.rm", registry.Params{"name": "demo", "tag": "latest"})
	call("workflow.rm last tag", "workflow.rm", registry.Params{"name": "demo", "tag": "1.0.0"})
	if err := os.Remove(filepath.Join(demo, "statuses", "work.md")); err != nil {
		t.Fatal(err)
	}
	call("workflow.validate invalid", "workflow.validate", registry.Params{"path": demo})

	// The script.* answers are the scripts module's; its own golden test
	// (internal/modules/scripts) keeps the entries this file had.
	sc := aliceFixture(t)
	fakeCalendar(t, sc, nil)
	schedule := func(label string) {
		t.Helper()
		value, err := h(t, "schedule.ls")(sc, registry.Params{"name": "alice"})
		if err != nil {
			t.Fatal(err)
		}
		recorder.record(label, value)
	}
	schedule("schedule.ls empty")
	addGoldenSchedule(t, sc)
	schedule("schedule.ls")
	recorder.check("workflows_responses.golden.json", *updateWorkflowsGolden)
}

func init() { typedModuleCallSets["workflows"] = workflowsTypedCalls }

// workflowsTypedCalls serves two workflow sources and one cron schedule of
// alice.
func workflowsTypedCalls(t *testing.T) (http.Handler, []typedCall) {
	c := workflowCtx(t)
	if err := agent.NewStore(c.Store).Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := agent.NewStore(c.Store).Create(agent.Agent{Name: "nobody-else", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	addGoldenSchedule(t, c.Ctx)
	demo := writeWorkflowSource(t, t.TempDir(), "1.0.0")
	rich := writeRichWorkflowSource(t)
	broken := writeWorkflowSource(t, t.TempDir(), "1.0.0")
	if err := os.Remove(filepath.Join(broken, "statuses", "work.md")); err != nil {
		t.Fatal(err)
	}
	return c.server.Handler(), []typedCall{
		{"POST", "/api/workflow-images/validate", "/api/workflow-images/validate", map[string]any{"path": rich}},
		{"POST", "/api/workflow-images/validate", "/api/workflow-images/validate", map[string]any{"path": broken}},
		{"GET", "/api/workflow-images", "/api/workflow-images", nil},
		{"POST", "/api/workflow-images/build", "/api/workflow-images/build", map[string]any{"path": demo, "wait": true}},
		{"POST", "/api/workflow-images/build", "/api/workflow-images/build", map[string]any{"path": rich, "wait": true}},
		{"GET", "/api/operations", "/api/operations", nil},
		{"GET", "/api/operations/{id}", "/api/operations/1", nil},
		{"GET", "/api/operations/{id}/log", "/api/operations/1/log", nil},
		{"GET", "/api/workflow-images", "/api/workflow-images", nil},
		{"GET", "/api/workflow-images/{name}/{tag}", "/api/workflow-images/demo/latest", nil},
		{"GET", "/api/workflow-images/{name}/{tag}", "/api/workflow-images/rich/0.1.0", nil},
		{"DELETE", "/api/workflow-images/{name}/{tag}", "/api/workflow-images/demo/latest", nil},
		{"DELETE", "/api/workflow-images/{name}/{tag}", "/api/workflow-images/demo/1.0.0", nil},
		{"GET", "/api/agents/{name}/schedules", "/api/agents/alice/schedules", nil},
		{"GET", "/api/agents/{name}/schedules", "/api/agents/nobody-else/schedules", nil},
	}
}
