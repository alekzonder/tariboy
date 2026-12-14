// Package moduleapitest serves the real module API to tests: a module's code
// under test calls the core through modkit.Client over a unix socket, and the
// core answers with the real handlers, a real store and the real mail service.
package moduleapitest

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// NewCore serves moduleapi.New with the mail service m, the event log of st,
// and the AI limits and AI usage of st on a unix socket under
// testutil.ShortDir(t) and returns the client of the module id, authenticated
// with a token minted for id. mail/send applies the kind rule (kindOwner). A
// test records AI requests with InsertAIRequests on the same st. The server
// stops when the test ends.
func NewCore(t testing.TB, st *store.Store, m *mail.Mail, id plugins.Identity) modkit.Core {
	t.Helper()
	agents := agent.NewStore(st)
	return NewClient(t, moduleapi.Config{Mail: m, Addresses: m, Events: modevents.New(st),
		Agents:    moduleapi.NewStoreReader(agents, groups.NewStore(st, time.Now)),
		Fields:    agents,
		Removing:  store.NewAgentReferences(st).Removing,
		KindOwner: kindOwner(id), AI: newAI(st), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, id)
}

// NewClient serves the configured core over a private Unix socket for id.
func NewClient(t testing.TB, cfg moduleapi.Config, id plugins.Identity) *modkit.Client {
	t.Helper()
	if cfg.Tokens == nil {
		cfg.Tokens = plugins.NewTokenRegistry(nil)
	}
	tok, err := cfg.Tokens.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(cfg)
	client := Serve(t, api, tok)
	t.Cleanup(api.StopOperations)
	return client
}

// NewComposeClient serves the private callback API for the trusted Compose module.
func NewComposeClient(t testing.TB, cfg moduleapi.Config) *modkit.Client {
	t.Helper()
	if cfg.Tokens == nil {
		cfg.Tokens = plugins.NewTokenRegistry(nil)
	}
	host := plugins.NewHost(plugins.HostConfig{Tokens: cfg.Tokens, PluginsDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t)})
	t.Cleanup(host.StopAll)
	env, err := host.AddEmbedded(plugins.Manifest{Name: "compose", Version: "1", ProtocolVersion: 2,
		Permissions: []string{modproto.PermComposeCallbacks, modproto.PermAgentsRead}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded("compose") })
	api := moduleapi.New(cfg)
	t.Cleanup(api.StopOperations)
	return Serve(t, api.PrivateHandler(), env.Token)
}

// Serve lets a test intercept requests and responses around the core.
func Serve(t testing.TB, handler http.Handler, token string) *modkit.Client {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "core.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return modkit.NewClient(sock, token)
}

// kindOwner is the KindOwner of the harness, as Host.MailKindOwner answers
// it: the module id owns the kinds of its manifest (id.Kinds) and the core
// owns plugins.CoreMailKinds, so mail/send applies the kind rule.
func kindOwner(id plugins.Identity) func(kind string) (string, bool) {
	return func(kind string) (string, bool) {
		switch {
		case slices.Contains(plugins.CoreMailKinds, kind):
			return plugins.CoreKindOwner, true
		case slices.Contains(id.Kinds, kind):
			return id.Name, true
		}
		return "", false
	}
}

// TasksIdentity is the token identity the plugin host derives from the
// manifest of the bundled core module tasks (internal/modules/tasks).
// TestTasksIdentityMatchesManifest in that package keeps the two equal.
func TasksIdentity() plugins.Identity {
	return plugins.Identity{
		Name: "tasks", Send: true, Protocol: modproto.ProtocolV2,
		Permissions: []string{
			modproto.PermMailSend, modproto.PermMailSendAs, modproto.PermMailClose, modproto.PermMailRead,
			modproto.PermMailAddresses, modproto.PermAILimits, modproto.PermAIUsage, modproto.PermEventsRead,
			modproto.PermIterationFocus, modproto.PermAgentsRead, modproto.PermAgentsFields,
			modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead, modproto.PermRuntimeEnvironment,
			modproto.PermAuditRedelivery, modproto.PermAgentsReferences,
		},
		AgentFields:       []string{modproto.AgentFieldCurrentGoalTaskKey},
		AddressSchemes:    []string{"queue"},
		Senders:           []string{"system:budget", "system:goal", "system:tasks", "system:workflow"},
		LegacyKeyPrefixes: []string{"task-goal:", "tn-"},
		Events: []string{
			modproto.EventAILimitExhausted, modproto.EventIterationFinished, modproto.EventAgentChanged,
			modproto.EventAgentConfigChanged, modproto.EventAgentCreated, modproto.EventAgentRemoved,
		},
		Kinds: []string{
			"task.question", "task.answered", "task.assigned", "task.triage", "task.goal", "task.budget_exhausted",
		},
		Bundled: true,
	}
}
