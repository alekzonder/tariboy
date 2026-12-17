package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/modules/scripts"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The API of a default installation is the core registry plus the commands
// of the core modules. Tests that describe that API (the OpenAPI snapshot,
// the typed responses) add the modules' manifest commands
// to BuildRegistry; the module itself is served in-process where a test calls
// its routes.

// scriptsManifest is the scripts module's manifest as an installation reads
// its module.json.
func scriptsManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	raw, err := json.Marshal(scripts.Manifest(version.Version))
	if err != nil {
		t.Fatal(err)
	}
	m, err := modulehost.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	return m
}

// defaultRegistry is BuildRegistry with the commands and groups of the core
// modules, registered as the gateway registers them.
func defaultRegistry(t *testing.T) *dispatch.Registry {
	t.Helper()
	reg := BuildRegistry()
	for _, m := range []modulehost.Manifest{scriptsManifest(t), tasksManifest(t), assessmentsManifest(t), storesManifest(t), composeManifest(t)} {
		cmds, groups, err := gateway.RegistryCommands(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range groups {
			if err := reg.RegisterGroup(g.Path, g.Summary); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range cmds {
			if err := reg.Register(c); err != nil {
				t.Fatal(err)
			}
		}
	}
	return reg
}

// scriptsGateway serves the scripts module in-process: it starts the module
// with a workdir under t.TempDir and core as its daemon, activates its
// manifest in reg through a gateway, and returns the gateway. The module runs
// scripts with the test binary as its __script-run wrapper (see TestMain).
func scriptsGateway(t *testing.T, reg *dispatch.Registry, core modkit.Core) *gateway.Gateway {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := scripts.New(scripts.Config{Version: version.Version, Self: self, Log: log})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, modkit.Env{Workdir: t.TempDir(), Core: core}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("scripts module did not stop")
		}
	})
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("scripts module stopped before it was ready: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("scripts module never became ready")
	}
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		return m.Handler(), name == scripts.Name
	})
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, log, nil)
	if err := gw.Activate(scriptsManifest(t)); err != nil {
		t.Fatal(err)
	}
	return gw
}

// scriptsCore is the daemon side the in-process scripts module talks to: the
// agents of one test, a launch environment that runs the command as it is,
// no legacy rows and an empty event log.
type scriptsCore struct {
	mu     sync.Mutex
	agents map[string]string // name -> agent directory
	cwd    string
	mail   []modproto.MailSendRequest
}

func newScriptsCore(t *testing.T, agents ...string) *scriptsCore {
	t.Helper()
	c := &scriptsCore{agents: map[string]string{}, cwd: t.TempDir()}
	root := t.TempDir()
	for _, name := range agents {
		c.agents[name] = filepath.Join(root, name)
	}
	return c
}

var _ modkit.Core = (*scriptsCore)(nil)

func (c *scriptsCore) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mail = append(c.mail, req)
	return modproto.MailSendResponse{Letters: []modproto.Letter{{From: req.From, To: req.To, Subject: req.Subject,
		Body: req.Text, Kind: req.Kind, Data: req.Data, NeedsReply: !req.Notice}}}, nil
}

// CloseMail and Letters are not used by the scripts module.
func (c *scriptsCore) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, errors.New("scriptsCore: CloseMail is not used")
}

func (c *scriptsCore) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, errors.New("scriptsCore: Letters is not used")
}

// The mail address calls are not used by the scripts module.
func (c *scriptsCore) SetMailAddresses(context.Context, []string) error {
	return errors.New("scriptsCore: SetMailAddresses is not used")
}

func (c *scriptsCore) AddMailAddress(context.Context, string) error {
	return errors.New("scriptsCore: AddMailAddress is not used")
}

func (c *scriptsCore) RemoveMailAddress(context.Context, string) error {
	return errors.New("scriptsCore: RemoveMailAddress is not used")
}

func (c *scriptsCore) MailPosition(context.Context) (int64, error) {
	return 0, errors.New("scriptsCore: MailPosition is not used")
}

// The AI calls are not used by the scripts module.
func (c *scriptsCore) SetAILimits(context.Context, []modproto.AILimit) (int, error) {
	return 0, errors.New("scriptsCore: SetAILimits is not used")
}

func (c *scriptsCore) AIUsageSum(context.Context, string, []modproto.AIUsageSet) (map[string]float64, error) {
	return nil, errors.New("scriptsCore: AIUsageSum is not used")
}

func (c *scriptsCore) AIUsageByLabel(context.Context, modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return nil, errors.New("scriptsCore: AIUsageByLabel is not used")
}

func (c *scriptsCore) Agents(context.Context) ([]modproto.AgentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]modproto.AgentView, 0, len(c.agents))
	for name := range c.agents {
		out = append(out, modproto.AgentView{Name: name, Enabled: true})
	}
	return out, nil
}

func (c *scriptsCore) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.agents[name]; !ok {
		return modproto.AgentView{}, &modkit.CoreError{Status: http.StatusNotFound, Code: "not_found", Msg: "agent " + name + " not found"}
	}
	return modproto.AgentView{Name: name, Enabled: true}, nil
}

// Group and iteration reads are not used by the scripts module.
func (c *scriptsCore) Groups(context.Context) ([]modproto.GroupView, error) {
	return nil, errors.New("scriptsCore: Groups is not used")
}

func (c *scriptsCore) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, errors.New("scriptsCore: RecentAgentIterations is not used")
}

func (c *scriptsCore) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, errors.New("scriptsCore: TerminalAgentIterations is not used")
}

func (c *scriptsCore) ProjectAgentField(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	return modproto.AgentView{}, errors.New("scriptsCore: ProjectAgentField is not used")
}

func (c *scriptsCore) Runtime(_ context.Context, agent string, req modproto.RuntimeRequest) (modproto.RuntimeResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	dir, ok := c.agents[agent]
	if !ok {
		return modproto.RuntimeResponse{}, &modkit.CoreError{Status: http.StatusNotFound, Code: "not_found", Msg: "agent " + agent + " not found"}
	}
	return modproto.RuntimeResponse{Cwd: c.cwd, Env: []string{"PATH=" + os.Getenv("PATH")}, Argv: req.Argv, AgentDir: dir}, nil
}

// Events answers an empty log, after waiting as the daemon does.
func (c *scriptsCore) Events(ctx context.Context, _ int64, _ []string, wait time.Duration) ([]modproto.Event, error) {
	if wait > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil, nil
}

func (c *scriptsCore) Handover(context.Context, string, int64, int) (modproto.HandoverResponse, error) {
	return modproto.HandoverResponse{Done: true}, nil
}

func (c *scriptsCore) HandoverDone(context.Context, string) error { return nil }

func init() { typedModuleCallSets["scripts"] = scriptsTypedCalls }

// scriptsTypedCalls serves the scripts module for alice through the gateway,
// with two once scripts, check and spare, that have finished; the calls then
// read them, remove spare, rerun and cancel check, and add two more scripts.
func scriptsTypedCalls(t *testing.T) (http.Handler, []typedCall) {
	reg := BuildRegistry()
	gw := scriptsGateway(t, reg, newScriptsCore(t, "alice"))
	server := api.NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	server.SetGateway(gw)
	handler := server.Handler()
	check := finishedScript(t, handler, "check")
	spare := finishedScript(t, handler, "spare")
	base := "/api/agents/alice/"
	return handler, []typedCall{
		{"GET", "/api/agents/{name}/scripts", base + "scripts", nil},
		{"GET", "/api/agents/{name}/scripts/{id}/runs", base + "scripts/" + check.Script.ID + "/runs", nil},
		{"GET", "/api/agents/{name}/script-runs/{id}", base + "script-runs/" + check.Run.ID, nil},
		{"GET", "/api/agents/{name}/script-runs/{id}/logs", base + "script-runs/" + check.Run.ID + "/logs", nil},
		{"DELETE", "/api/agents/{name}/scripts/{id}", base + "scripts/" + spare.Script.ID, nil},
		{"POST", "/api/agents/{name}/scripts/{id}/rerun", base + "scripts/" + check.Script.ID + "/rerun", nil},
		{"POST", "/api/agents/{name}/script-targets/{id}/cancel", base + "script-targets/" + check.Script.ID + "/cancel", nil},
		{"POST", "/api/agents/{name}/scripts/run", base + "scripts/run", map[string]any{"script_name": "once", "description": "once", "command": "true"}},
		{"POST", "/api/agents/{name}/scripts/schedule", base + "scripts/schedule", map[string]any{"script_name": "poll", "description": "poll repo", "command": "true", "interval_seconds": 60}},
	}
}

// scriptStarted is the part of a script.run answer the call set needs.
type scriptStarted struct {
	Script struct {
		ID string `json:"id"`
	} `json:"script"`
	Run struct {
		ID string `json:"id"`
	} `json:"run"`
}

// finishedScript runs the once script name ("true") for alice through h and
// waits until its run has succeeded.
func finishedScript(t *testing.T, h http.Handler, name string) scriptStarted {
	t.Helper()
	server := httptest.NewServer(h)
	defer server.Close()
	status, body := rawRequest(t, server.Client(), "POST", server.URL+"/api/agents/alice/scripts/run",
		map[string]any{"script_name": name, "description": name, "command": "true"})
	var env struct {
		Result scriptStarted `json:"result"`
	}
	if err := json.Unmarshal(body, &env); status != http.StatusOK || err != nil || env.Result.Run.ID == "" {
		t.Fatalf("script.run %s = %d %s (%v)", name, status, body, err)
	}
	last := ""
	if !testutil.WaitFor(15*time.Second, func() bool {
		_, body := rawRequest(t, server.Client(), "GET", server.URL+"/api/agents/alice/script-runs/"+env.Result.Run.ID, nil)
		var run struct {
			Result struct {
				Status string `json:"status"`
			} `json:"result"`
		}
		last = string(body)
		return json.Unmarshal(body, &run) == nil && run.Result.Status == "succeeded"
	}) {
		t.Fatalf("script %s never succeeded: %s", name, last)
	}
	return env.Result
}
