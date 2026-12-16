package tasksmodule

import (
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The core refuses a reply to a task question and shows its prompt hint from
// these kinds; the texts are the ones the core wrote before they moved here.
func TestTasksManifestMailKinds(t *testing.T) {
	t.Parallel()
	want := []modproto.MailKind{
		{
			Kind: "task.question",
			Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
				Code:    "answer_on_task",
				Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
			}},
			PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
		},
		{Kind: "task.answered"},
		{Kind: "task.assigned"},
		{Kind: "task.triage"},
		{Kind: "task.goal"},
		{Kind: "task.budget_exhausted"},
	}
	got := ProcessManifest("0.200.0").Mail.Kinds
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mail kinds = %+v\nwant %+v", got, want)
	}
	// The parsed manifest keeps them: an installation reads them the same way.
	if parsed := parsedManifest(t).Mail.Kinds; !reflect.DeepEqual(parsed, want) {
		t.Fatalf("parsed mail kinds = %+v\nwant %+v", parsed, want)
	}
}

// Tasks sends its letters through the module API: as the causing agent or
// user (mail.send_as), as its system senders, with the keys it used before
// the move (legacy prefixes), and it closes and reads letters of its kinds.
// Its queues are addresses of the scheme queue it registers
// (mail.addresses). It registers the task budgets as AI limits of the core
// (ai.limits), reads the AI usage of its tasks (ai.usage), and reads the
// event ai.limit.exhausted of a refused request, the end of each iteration
// (iteration.finished) and the changes of agents (agent.changed)
// (events.read). agents.read covers the narrow agent, group and iteration
// projections. An agent's Goal selection in the middle of an iteration sets
// the iteration's lease labels and focus key (iteration.focus).
func TestTasksManifestMailPermissions(t *testing.T) {
	t.Parallel()
	m := ProcessManifest("0.200.0")
	wantPerms := []string{modproto.PermMailSend, modproto.PermMailSendAs, modproto.PermMailClose, modproto.PermMailRead,
		modproto.PermMailAddresses, modproto.PermAILimits, modproto.PermAIUsage, modproto.PermEventsRead,
		modproto.PermIterationFocus, modproto.PermAgentsRead, modproto.PermAgentsFields, modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead,
		modproto.PermRuntimeEnvironment, modproto.PermAuditRedelivery, modproto.PermAgentsReferences}
	if !reflect.DeepEqual(m.Permissions, wantPerms) {
		t.Fatalf("permissions = %v, want %v", m.Permissions, wantPerms)
	}
	wantEvents := []string{
		modproto.EventAILimitExhausted, modproto.EventIterationFinished, modproto.EventAgentChanged,
		modproto.EventAgentConfigChanged, modproto.EventAgentCreated, modproto.EventAgentRemoved,
	}
	if !reflect.DeepEqual(m.Events, wantEvents) {
		t.Fatalf("events = %v, want %v", m.Events, wantEvents)
	}
	if !reflect.DeepEqual(m.Mail.AddressSchemes, []string{"queue"}) {
		t.Fatalf("address schemes = %v, want [queue]", m.Mail.AddressSchemes)
	}
	wantSenders := []string{"system:budget", "system:goal", "system:tasks", "system:workflow"}
	if !reflect.DeepEqual(m.Mail.Senders, wantSenders) {
		t.Fatalf("senders = %v, want %v", m.Mail.Senders, wantSenders)
	}
	wantPrefixes := []string{"task-goal:", "tn-"}
	if !reflect.DeepEqual(m.Mail.LegacyKeyPrefixes, wantPrefixes) {
		t.Fatalf("legacy key prefixes = %v, want %v", m.Mail.LegacyKeyPrefixes, wantPrefixes)
	}
}

// moduleapitest.TasksIdentity, the identity the tests of the Tasks family
// call the module API with, is the identity the module host mints for the
// shipped module from its manifest.
func TestTasksIdentityMatchesManifest(t *testing.T) {
	t.Parallel()
	tokens, token := embeddedTasksToken(t)
	got, ok := tokens.Resolve(token)
	if !ok {
		t.Fatal("the token of the embedded module does not resolve")
	}
	if !got.CanReferenceAgents() {
		t.Fatal("Tasks identity cannot hold agent references")
	}
	if !got.CanAuditRedelivery() {
		t.Fatal("embedded token cannot audit redelivery")
	}
	if got.Lifetime() == nil {
		t.Fatal("embedded token has no lifetime")
	}
	// The fixture describes the manifest fields shared across token lifetimes.
	actual, want := reflect.ValueOf(got), reflect.ValueOf(moduleapitest.TasksIdentity())
	for field := range reflect.TypeFor[modulehost.Identity]().Fields() {
		if !field.IsExported() {
			continue
		}
		a, w := actual.FieldByIndex(field.Index).Interface(), want.FieldByIndex(field.Index).Interface()
		if !reflect.DeepEqual(a, w) {
			t.Errorf("host identity %s = %#v, want %#v", field.Name, a, w)
		}
	}
}

func embeddedTasksToken(t *testing.T) (*modulehost.TokenRegistry, string) {
	t.Helper()
	manifest, err := modulehost.ManifestOf(ProcessManifest("0.200.0"))
	if err != nil {
		t.Fatal(err)
	}
	tokens := modulehost.NewTokenRegistry(nil)
	host := modulehost.NewHost(modulehost.HostConfig{
		Store: modulehost.NewStore(storetest.Open(t), nil), Tokens: tokens,
		ModulesDir:        filepath.Join(testutil.ShortDir(t), "modules"),
		EmbeddedSocketDir: filepath.Join(testutil.ShortDir(t), "modules"),
		DaemonSocket:      "/tmp/d.sock", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	env, err := host.AddEmbedded(manifest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(Name) })
	return tokens, env.Token
}
