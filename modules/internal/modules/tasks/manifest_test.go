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
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// parsedManifest reads the module's manifest the way an installation reads
// module.json: through JSON, the daemon's manifest parser and Validate.
func parsedManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	raw, err := json.Marshal(ProcessManifest("0.200.0"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := modulehost.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	return m
}

func TestTasksManifestProcess(t *testing.T) {
	t.Parallel()
	m := parsedManifest(t)
	if m.Name != "tasks" || m.Version != "0.200.0" || m.ProtocolVersion != modproto.ProtocolV2 || m.Exec != "tariboy-module-tasks" {
		t.Fatalf("identity = %s %s %d %s", m.Name, m.Version, m.ProtocolVersion, m.Exec)
	}
	if want := []modproto.AgentBin{{Name: "ttasks", Exec: "tariboy-tasks"}}; !slices.Equal(m.AgentBins, want) {
		t.Errorf("agent_bins = %+v, want %+v", m.AgentBins, want)
	}
	if want := []modproto.AgentData{{Name: "task_agent_goals", OnRemove: "delete", Backup: true}}; !slices.Equal(m.AgentData, want) {
		t.Errorf("agent_data = %+v, want %+v", m.AgentData, want)
	}
	if len(m.LegacyTables) != 0 {
		t.Errorf("unexpected legacy_tables = %v", m.LegacyTables)
	}
	wantHooks := []string{"agent.export", "agent.import", "agent.remove.check", "data.snapshot", "iteration.prepare", "mail.tidy", "maintenance.nightly", "module.stop"}
	if !slices.Equal(m.Hooks, wantHooks) {
		t.Errorf("hooks = %v, want %v", m.Hooks, wantHooks)
	}
}

func TestTasksManifestDeclaresExactlyTheGoalAgentField(t *testing.T) {
	t.Parallel()
	m := ProcessManifest("0.200.0")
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

func TestManifestDeclaresTheIterationHooksWithAPreparer(t *testing.T) {
	t.Parallel()
	if hooks := New(Config{Version: "0.200.0"}).FullManifest().Hooks; len(hooks) != 0 {
		t.Fatalf("hooks without a Preparer = %v; want none", hooks)
	}
	m, err := modulehost.ManifestOf(New(Config{Version: "0.200.0", Prepare: &Preparer{}}).FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{modproto.HookIterationPrepare, modproto.HookMailTidy}; !slices.Equal(m.Hooks, want) {
		t.Fatalf("hooks = %v; want %v", m.Hooks, want)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	host := modulehost.NewHost(modulehost.HostConfig{
		Store: modulehost.NewStore(storetest.Open(t), nil), Tokens: modulehost.NewTokenRegistry(nil),
		ModulesDir:        filepath.Join(testutil.ShortDir(t), "modules"),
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
	if hooks := New(Config{Version: "0.200.0"}).FullManifest().Hooks; slices.Contains(hooks, hook) {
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
	manifest, err := modulehost.ManifestOf(m.FullManifest())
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
