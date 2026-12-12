package tasksmodule

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// parsedManifest reads the module's manifest the way an installation reads
// plugin.json: through JSON, the daemon's manifest parser and Validate.
func parsedManifest(t *testing.T) plugins.Manifest {
	t.Helper()
	raw, err := json.Marshal(Manifest("0.200.0"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugins.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.Exec != "" {
		t.Fatalf("exec = %q, want empty: the embedded module has no executable", m.Exec)
	}
	// Validate requires an executable, which an embedded module does not
	// have (the host checks it with AddEmbedded). A placeholder on the parsed
	// copy lets every other rule run.
	checked := m
	checked.Exec = "embedded-placeholder"
	if err := checked.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	return m
}

func TestTasksManifestDeclaresExactlyTheGoalAgentField(t *testing.T) {
	t.Parallel()
	m := Manifest("0.200.0")
	want := []string{modproto.AgentFieldCurrentGoalTaskKey}
	if !slices.Equal(m.AgentFields, want) {
		t.Fatalf("agent_fields = %v; want %v", m.AgentFields, want)
	}
	if !slices.Contains(m.Permissions, modproto.PermAgentsFields) {
		t.Fatalf("permissions = %v; want %s", m.Permissions, modproto.PermAgentsFields)
	}
}

// The groups are the ones the daemon registered for the task commands before
// they moved to this module; tariboy help lists the tasks group from here.
func TestManifestGroupsKeepTheDaemonSummaries(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"tasks":                   "Manage native Tariboy tasks",
		"tasks.queue":             "Manage native task queues",
		"tasks.queue.pool":        "Manage task queue agent pools",
		"tasks.queue.trigger":     "Manage task queue workflow triggers",
		"tasks.queue.workflow":    "Bind a workflow image to a task queue",
		"tasks.queue.secret":      "Manage the secrets workflow scripts of a task queue receive",
		"tasks.queue.env":         "Manage the plain env vars workflow scripts of a task queue receive",
		"tasks.queue.source":      "Inspect the workflow sources that create tasks in a task queue",
		"tasks.artifacts":         "Manage workflow task artifacts",
		"tasks.workflow":          "Inspect and move workflow tasks",
		"tasks.workflow.requests": "Read transition requests of workflow tasks",
		"tasks.workflow.runs":     "Read script runs of workflow tasks",
		"tasks.comments":          "Manage native task comments",
		"tasks.waits":             "Manage the open questions of native tasks",
		"tasks.relations":         "Manage native task relations",
	}
	groups := parsedManifest(t).API.Groups
	if len(groups) != len(want) {
		t.Fatalf("groups = %+v", groups)
	}
	for _, g := range groups {
		if want[g.Path] != g.Summary {
			t.Errorf("group %s = %q, want %q", g.Path, g.Summary, want[g.Path])
		}
	}
	if n := len(Commands("0.200.0")); n != 63 {
		t.Errorf("commands = %d, want 63", n)
	}
}

// With a Preparer the module declares iteration.prepare and mail.tidy, and
// the host takes the manifest as that of an embedded module; without one it
// declares no hook.
func TestManifestDeclaresTheIterationHooksWithAPreparer(t *testing.T) {
	t.Parallel()
	if hooks := Manifest("0.200.0").Hooks; len(hooks) != 0 {
		t.Fatalf("hooks without a Preparer = %v; want none", hooks)
	}
	m, err := plugins.ManifestOf(New(Config{Version: "0.200.0", Prepare: &Preparer{}}).FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{modproto.HookIterationPrepare, modproto.HookMailTidy}; !slices.Equal(m.Hooks, want) {
		t.Fatalf("hooks = %v; want %v", m.Hooks, want)
	}
	checked := m
	checked.Exec = "embedded-placeholder"
	if err := checked.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	host := plugins.NewHost(plugins.HostConfig{
		Store: plugins.NewStore(storetest.Open(t), nil), Tokens: plugins.NewTokenRegistry(nil),
		PluginsDir:        filepath.Join(testutil.ShortDir(t), "plugins"),
		EmbeddedSocketDir: filepath.Join(testutil.ShortDir(t), "modules"),
		DaemonSocket:      "/tmp/d.sock", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if _, err := host.AddEmbedded(m); err != nil {
		t.Fatalf("embedded manifest with the hooks refused: %v", err)
	}
	t.Cleanup(func() { host.StopEmbedded(Name) })
}

// hookCall posts body to the hook name of h and returns the status and the
// decoded envelope.
func hookCall(t *testing.T, h http.Handler, name string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/hooks/"+name, bytes.NewReader(raw)))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v in %s", name, err, rec.Body)
	}
	return rec.Code, out
}

// The module serves both hooks with its Preparer; an error of a preparation
// is answered with the error's own text as its message.
func TestModuleServesTheIterationHooks(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	stale := staleLetterOf(t, e)
	h := New(Config{Version: "0.200.0", Prepare: e.preparer()}).Handler()

	code, out := hookCall(t, h, modproto.HookIterationPrepare, request())
	result, _ := out["result"].(map[string]any)
	focus, _ := result["focus"].(map[string]any)
	if code != http.StatusOK || focus["key"] != "FLEX-goal" || focus["mode"] != "flexible" {
		t.Fatalf("iteration.prepare = %d %v", code, out)
	}
	ghost := request()
	ghost.Agent = "ghost"
	code, out = hookCall(t, h, modproto.HookIterationPrepare, ghost)
	errBody, _ := out["error"].(map[string]any)
	if msg, _ := errBody["message"].(string); code != http.StatusInternalServerError || msg != "read current agent goal: "+sql.ErrNoRows.Error() {
		t.Fatalf("iteration.prepare of an unknown agent = %d %v", code, out)
	}

	code, out = hookCall(t, h, modproto.HookMailTidy, modproto.MailTidyRequest{Agent: prepareAgent})
	result, _ = out["result"].(map[string]any)
	if code != http.StatusOK || result["closed"] != float64(1) || e.open(t, stale) {
		t.Fatalf("mail.tidy = %d %v; want the stale letter closed", code, out)
	}
}

func TestMaintenanceNightlyManifest(t *testing.T) {
	t.Parallel()
	const hook = modproto.HookMaintenanceNightly
	if parsedManifest(t).HasHook(hook) {
		t.Fatal("nightly hook declared without cleanup")
	}

	cutoff := time.Date(2026, 10, 12, 3, 0, 0, 123456789, time.UTC)
	calls := 0
	m := New(Config{Version: "0.200.0", Nightly: func(_ context.Context, got time.Time) (map[string]int64, error) {
		calls++
		if !got.Equal(cutoff) {
			t.Errorf("cutoff = %v, want %v", got, cutoff)
		}
		return map[string]int64{"tasks": 2}, errors.New("task_idempotency: failed")
	}})
	manifest, err := plugins.ManifestOf(m.FullManifest())
	if err != nil || !slices.Equal(manifest.Hooks, []string{hook}) {
		t.Fatalf("nightly manifest hooks = %v, err = %v", manifest.Hooks, err)
	}

	h := m.Handler()
	for _, bad := range []any{
		modproto.MaintenanceNightlyRequest{RetentionDays: 31},
		modproto.MaintenanceNightlyRequest{Cutoff: cutoff},
		map[string]any{"retention_days": 31, "cutoff": "invalid"},
	} {
		if code, out := hookCall(t, h, hook, bad); code != http.StatusBadRequest || calls != 0 {
			t.Fatalf("bad request %v = %d %v, calls = %d", bad, code, out, calls)
		}
	}
	code, out := hookCall(t, h, hook, modproto.MaintenanceNightlyRequest{RetentionDays: 31, Cutoff: cutoff})
	result, _ := out["result"].(map[string]any)
	deleted, _ := result["deleted"].(map[string]any)
	if calls != 1 || code != http.StatusOK || out["ok"] != true || deleted["tasks"] != float64(2) ||
		len(deleted) != 1 || result["error"] != "task_idempotency: failed" {
		t.Fatalf("nightly = %d %v, calls = %d", code, out, calls)
	}
}

func TestManifestWorkflowImageDeadlines(t *testing.T) {
	t.Parallel()
	rules := OperatorDeadlines()
	if len(rules) != 7 {
		t.Fatalf("deadlines: %v", rules)
	}
	for _, cmd := range Commands("0.200.0") {
		if !strings.HasPrefix(cmd.Path, "workflow.") {
			continue
		}
		pattern := cmd.HTTP.Method + " " + cmd.HTTP.Path
		want := modproto.DeadlineCaller
		if cmd.Path == "workflow.build" {
			want = modproto.DeadlineWait
		}
		if rules[pattern] != want {
			t.Errorf("%s deadline = %s, want %s", pattern, rules[pattern], want)
		}
		delete(rules, pattern)
	}
	for _, route := range Manifest("0.200.0").API.RawRoutes {
		if route.Stream {
			continue
		}
		pattern := route.Method + " " + route.Path
		if rules[pattern] != modproto.DeadlineCaller {
			t.Errorf("%s deadline = %s", pattern, rules[pattern])
		}
		delete(rules, pattern)
	}
	if len(rules) != 0 || len(OperatorDeadlines()) != 7 {
		t.Fatalf("unexpected or shared deadlines: %v", rules)
	}
}
