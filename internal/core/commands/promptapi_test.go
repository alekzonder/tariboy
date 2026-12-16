package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
)

func imageSHA256(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestContextGetSet(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "smoke", OnTimeout: "restart", OnError: "restart"})

	// missing CONTEXT.md reads as empty, not an error
	res, err := h(t, "context.get")(c, registry.Params{"name": "smoke"})
	if err != nil || res.(AgentContextResult).Context != "" {
		t.Fatalf("context.get on missing file: %v err=%v", res, err)
	}

	if _, err := h(t, "context.set")(c, registry.Params{"name": "smoke", "text": "remember X"}); err != nil {
		t.Fatal(err)
	}
	res, err = h(t, "context.get")(c, registry.Params{"name": "smoke"})
	if err != nil || res.(AgentContextResult).Context != "remember X" {
		t.Fatalf("context.get after set: %v err=%v", res, err)
	}

	l := agentdir.New(agentsDir(c), "smoke")
	data, err := os.ReadFile(l.ContextPath())
	if err != nil || string(data) != "remember X" {
		t.Fatalf("CONTEXT.md on disk = %q err=%v", data, err)
	}
}

func TestContextGetUnknownAgent(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	if _, err := h(t, "context.get")(c, registry.Params{"name": "ghost"}); err == nil {
		t.Fatal("expected not_found error")
	}
}

func TestPromptGet(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "smoke", UserPrompt: "focus on X", OnTimeout: "restart", OnError: "restart"})

	l := agentdir.New(agentsDir(c), "smoke")
	if err := os.MkdirAll(l.ImageDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "PROMPT.md"), []byte("# image prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema_version":1,"name":"basic","tag":"latest","layers":[{"name":"system","sha256":"abc"}]}`
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h(t, "context.set")(c, registry.Params{"name": "smoke", "text": "remember X"}); err != nil {
		t.Fatal(err)
	}

	res, err := h(t, "prompt.get")(c, registry.Params{"name": "smoke"})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(AgentPromptPreview)
	prompt := out.Prompt
	for _, want := range []string{"# You are agent smoke", "# image prompt", "remember X", "focus on X"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if len(out.Layers) != 1 {
		t.Fatalf("layers = %v", out.Layers)
	}
	if _, ok := out.Layers[0].(image.Layer); !ok {
		t.Fatalf("layers = %v", out.Layers)
	}
}

func TestPromptGetNotProvisioned(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "smoke", OnTimeout: "restart", OnError: "restart"})
	if _, err := h(t, "prompt.get")(c, registry.Params{"name": "smoke"}); err == nil {
		t.Fatal("expected error for unprovisioned agent")
	}
}

func TestPromptPreviewBareHasNoTaskProcessingOrder(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "bare", ImageRef: image.BareRef.String()}); err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(agentsDir(c), "bare")
	if err := os.MkdirAll(l.ImageDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "manifest.json"), []byte(`{"schema_version":2,"name":"bare","tag":"latest"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := h(t, "prompt.get")(c, registry.Params{"name": "bare"})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(AgentPromptPreview).Prompt; got != "" {
		t.Fatalf("bare preview = %q", got)
	}
}

func TestPromptPreviewV2UsesTemplateWithoutDrainingRuntimeMessages(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "v2", UserPrompt: "USER", Enabled: true, OnTimeout: "restart", OnError: "restart"})
	private := taskstest.Open(t)
	taskService := commandTasks(private, time.Now)
	if _, err := taskService.CreateQueue(context.Background(), tasks.CustomerActor("customer"), tasks.CreateQueueInput{Prefix: "NOGL", Name: "No goal runtime"}); err != nil {
		t.Fatal(err)
	}
	if _, err := taskService.CreateTask(context.Background(), tasks.CustomerActor("customer"), tasks.CreateTaskInput{
		Queue: "NOGL", Title: "Selected independently of template", Assignee: "agent:v2",
	}); err != nil {
		t.Fatal(err)
	}
	c.PrepareIteration = modulePreview(private, taskService, nil)
	l := agentdir.New(agentsDir(c), "v2")
	if err := os.MkdirAll(filepath.Join(l.ImageDir(), "prompt", "layers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "manifest.json"), []byte(`{"schema_version":2,"name":"x","tag":"latest"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "prompt", "layers", "000.md"), []byte("STATIC"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries := []image.TemplateEntry{{Kind: "file", ArchivePath: "prompt/layers/000.md", Size: 6, SHA256: imageSHA256("STATIC")}, {Kind: "runtime", Runtime: "messages"}, {Kind: "runtime", Runtime: "user-prompt"}}
	templateSHA, err := image.PromptTemplateHash(entries)
	if err != nil {
		t.Fatal(err)
	}
	template, err := json.Marshal(image.PromptTemplate{SchemaVersion: 2, Entries: entries, SHA256: templateSHA})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "prompt", "template.json"), template, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := h(t, "prompt.get")(c, registry.Params{"name": "v2"})
	if err != nil {
		t.Fatal(err)
	}
	prompt := res.(AgentPromptPreview).Prompt
	if !strings.Contains(prompt, "STATIC") || !strings.Contains(prompt, "[runtime: messages]") || strings.Contains(prompt, "[runtime: awaiting-replies]") || !strings.Contains(prompt, "USER") {
		t.Fatalf("prompt = %q", prompt)
	}
	if strings.Count(prompt, "# Task Processing Order") != 1 || strings.Count(prompt, "## Messages") != 1 {
		t.Fatalf("messages runtime was not rendered as one group: %q", prompt)
	}
	if !strings.Contains(prompt, "title: Selected independently of template") {
		t.Fatalf("template-independent goal not shown: %q", prompt)
	}
	// The preview shows the Goal and stores nothing.
	if got, err := as.Get("v2"); err != nil || got.CurrentGoalTaskKey != "" {
		t.Fatalf("preview stored goal %q, err=%v", got.CurrentGoalTaskKey, err)
	}
}

func TestPromptPreviewV2RendersAuthoritativeGoal(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{
		Name: "v2", Enabled: true,
		OnTimeout: "restart", OnError: "restart",
	}); err != nil {
		t.Fatal(err)
	}
	private := taskstest.Open(t)
	taskService := commandTasks(private, func() time.Time {
		return time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	})
	ctx := context.Background()
	if _, err := taskService.CreateQueue(ctx, tasks.CustomerActor("customer"), tasks.CreateQueueInput{Prefix: "GOAL", Name: "Goals"}); err != nil {
		t.Fatal(err)
	}
	goal, err := taskService.CreateTask(ctx, tasks.CustomerActor("customer"), tasks.CreateTaskInput{
		Queue: "GOAL", Title: "Render goal", Description: "line one\nline two",
		Assignee: "agent:v2", Priority: tasks.PriorityP1,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.PrepareIteration = modulePreview(private, taskService, nil)

	l := agentdir.New(agentsDir(c), "v2")
	if err := os.MkdirAll(filepath.Join(l.ImageDir(), "prompt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "manifest.json"), []byte(`{"schema_version":2,"name":"x","tag":"latest"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	entries := []image.TemplateEntry{{Kind: "runtime", Runtime: "goal"}}
	templateSHA, err := image.PromptTemplateHash(entries)
	if err != nil {
		t.Fatal(err)
	}
	template, err := json.Marshal(image.PromptTemplate{SchemaVersion: 2, Entries: entries, SHA256: templateSHA})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "prompt", "template.json"), template, 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := h(t, "prompt.get")(c, registry.Params{"name": "v2"})
	if err != nil {
		t.Fatal(err)
	}
	prompt := res.(AgentPromptPreview).Prompt
	for _, want := range []string{"# Task Processing Order", "## Goal", "key: " + goal.Key + "\ntitle: Render goal\npriority: P1\nstatus: open\ndescription: line one\nline two", "do not merge it yourself"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("missing %q in %s", want, prompt)
		}
	}
}

// provisionPromptImage writes a schema-v2 template image, or a schema-v1
// PROMPT.md image, for agent name.
func provisionPromptImage(t *testing.T, c *dispatch.Ctx, name string, schema int) {
	t.Helper()
	l := agentdir.New(agentsDir(c), name)
	if err := os.MkdirAll(filepath.Join(l.ImageDir(), "prompt"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema_version":1,"name":"x","tag":"latest"}`
	if schema == 2 {
		manifest = `{"schema_version":2,"name":"x","tag":"latest"}`
		entries := []image.TemplateEntry{{Kind: "runtime", Runtime: "goal"}}
		templateSHA, err := image.PromptTemplateHash(entries)
		if err != nil {
			t.Fatal(err)
		}
		template, err := json.Marshal(image.PromptTemplate{SchemaVersion: 2, Entries: entries, SHA256: templateSHA})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.ImageDir(), "prompt", "template.json"), template, 0o600); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(filepath.Join(l.ImageDir(), "PROMPT.md"), []byte("# image prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ImageDir(), "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPromptPreviewStatesIterationMode(t *testing.T) {
	t.Parallel()
	lines := map[string]string{
		"workflow": "Iteration mode: `workflow`. The goal task follows a workflow: the status instructions in the Goal section set the process.",
		"flexible": "Iteration mode: `flexible`. The goal task has no workflow: your image instructions set the process.",
		"request":  "Iteration mode: `request`. No goal task is selected: work from the one-shot instruction or the messages.",
	}
	for _, tt := range []struct {
		mode   string
		schema int
	}{{"workflow", 2}, {"flexible", 2}, {"request", 2}, {"workflow", 1}} {
		c, as, _ := ctxWithStore(t)
		if err := as.Create(agent.Agent{Name: "dev", Enabled: true, OnTimeout: "restart", OnError: "restart"}); err != nil {
			t.Fatal(err)
		}
		private := taskstest.Open(t)
		svc := commandTasks(private, time.Now)
		c.PrepareIteration = modulePreview(private, svc, nil)
		if tt.mode != "request" {
			ctx := context.Background()
			if _, err := svc.CreateQueue(ctx, tasks.CustomerActor("customer"), tasks.CreateQueueInput{Prefix: "MODE", Name: "Modes"}); err != nil {
				t.Fatal(err)
			}
			task, err := svc.CreateTask(ctx, tasks.CustomerActor("customer"), tasks.CreateTaskInput{Queue: "MODE", Title: "Mode task", Assignee: "agent:dev"})
			if err != nil {
				t.Fatal(err)
			}
			if tt.mode == "workflow" {
				// No workflow image store is wired, so the module takes the
				// workflow-data fallback; the mode still comes from the row.
				if _, err := private.DB.Exec(`UPDATE tasks SET workflow_digest = 'd1', workflow_status = 'implement' WHERE id = ?`, task.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		provisionPromptImage(t, c, "dev", tt.schema)
		res, err := h(t, "prompt.get")(c, registry.Params{"name": "dev"})
		if err != nil {
			t.Fatalf("%s v%d: %v", tt.mode, tt.schema, err)
		}
		prompt := res.(AgentPromptPreview).Prompt
		before, _, found := strings.Cut(prompt, "## One-shot")
		if !found || !strings.Contains(before, lines[tt.mode]+"\n\n") || strings.Count(prompt, "Iteration mode: ") != 1 {
			t.Fatalf("%s v%d: mode line missing, misplaced or repeated in %s", tt.mode, tt.schema, prompt)
		}
	}
}
