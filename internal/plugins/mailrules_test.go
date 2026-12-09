package plugins

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// kindModuleJSON is an installable module that owns the letter kind kind and
// the address scheme scheme; an empty value leaves the field out.
func kindModuleJSON(name, version, kind, scheme string) string {
	perms := `"mail.send"`
	mail := `"send":true`
	if kind != "" {
		perms += `,"mail.close"`
		mail += `,"kinds":[{"kind":"` + kind + `","reply":{"refuse":{"code":"answer_on_task","message":"letter {letter.id}: answer on {data.task_key}"}},"prompt_hint":"answer on {data.task_key}"}]`
	}
	if scheme != "" {
		perms += `,"mail.addresses"`
		mail += `,"address_schemes":["` + scheme + `"]`
	}
	return `{"name":"` + name + `","version":"` + version + `","protocol_version":2,"exec":"run.sh","permissions":[` + perms + `],"mail":{` + mail + `}}`
}

func TestInstallRejectsMailKindAndSchemeConflicts(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("first", "1.0.0", "ticket.question", "tickets"))); err != nil {
		t.Fatalf("first owner rejected: %v", err)
	}
	for _, tc := range []struct{ name, kind, scheme, want string }{
		{"same kind", "ticket.question", "", `mail kind "ticket.question"`},
		{"same scheme", "", "tickets", `address scheme "tickets"`},
	} {
		_, err := h.Install(writeModuleSource(t, kindModuleJSON("second", "1.0.0", tc.kind, tc.scheme)))
		ue := wantUserError(t, err, "capability_conflict", http.StatusConflict)
		if !strings.Contains(ue.Msg, tc.want) || !strings.Contains(ue.Msg, "plugin first") {
			t.Errorf("%s: message %q does not name %s and the owner", tc.name, ue.Msg, tc.want)
		}
	}
	// The owner may upgrade, and another kind and scheme are free.
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("first", "1.1.0", "ticket.question", "tickets"))); err != nil {
		t.Fatalf("upgrade of the owner rejected: %v", err)
	}
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("second", "1.0.0", "ticket.closed", "issues"))); err != nil {
		t.Fatalf("other kind and scheme rejected: %v", err)
	}
}

// embeddedKindManifest is the demo embedded module owning task.question and
// the scheme tickets.
func embeddedKindManifest() Manifest {
	m := embeddedManifest()
	m.Permissions = append(m.Permissions, modproto.PermMailClose, modproto.PermMailAddresses)
	m.Mail.Kinds = []modproto.MailKind{{Kind: "task.question", PromptHint: "embedded hint"}}
	m.Mail.AddressSchemes = []string{"tickets"}
	return m
}

func TestEmbeddedModuleOwnsItsMailKindsAndSchemes(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.Runner = nameRunner{} })
	if _, err := h.AddEmbedded(embeddedKindManifest()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, scheme, want string }{
		{"task.question", "", `mail kind "task.question"`},
		{"", "tickets", `address scheme "tickets"`},
	} {
		_, err := h.Install(writeModuleSource(t, kindModuleJSON("other", "1.0.0", tc.kind, tc.scheme)))
		ue := wantUserError(t, err, "capability_conflict", http.StatusConflict)
		if !strings.Contains(ue.Msg, tc.want) || !strings.Contains(ue.Msg, "plugin demo already") {
			t.Errorf("message %q does not name %s and the embedded module", ue.Msg, tc.want)
		}
	}
	rule, ok := h.MailKindRule("task.question")
	if !ok || rule.PromptHint != "embedded hint" {
		t.Fatalf("MailKindRule of the embedded module = %+v, %v", rule, ok)
	}
}

func TestMailKindRuleFollowsEnabledModules(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, ok := h.MailKindRule("task.question"); ok {
		t.Fatal("a rule without any module")
	}
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("mod", "1.0.0", "task.question", ""))); err != nil {
		t.Fatal(err)
	}
	rule, ok := h.MailKindRule("task.question")
	want := modproto.MailKind{Kind: "task.question",
		Reply:      &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{Code: "answer_on_task", Message: "letter {letter.id}: answer on {data.task_key}"}},
		PromptHint: "answer on {data.task_key}"}
	if !ok || !reflect.DeepEqual(rule, want) {
		t.Fatalf("MailKindRule = %+v, %v; want %+v", rule, ok, want)
	}
	if _, ok := h.MailKindRule("task.answered"); ok {
		t.Fatal("a rule for a kind no module declares")
	}
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	if rule, ok := h.MailKindRule("task.question"); ok {
		t.Fatalf("MailKindRule after Disable = %+v", rule)
	}
	if _, err := h.Enable("mod"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.MailKindRule("task.question"); !ok {
		t.Fatal("no rule after Enable")
	}
}

// TestInspectShowsOnlyTheMailFlags: the inspect view of a module that owns
// kinds and schemes carries the send and receive flags of its mail section
// and nothing else (plugin.inspect returns PluginMail, which has only those).
func TestInspectShowsOnlyTheMailFlags(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.Runner = nameRunner{} })
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("mod", "1.0.0", "ticket.question", "tickets"))); err != nil {
		t.Fatal(err)
	}
	embedded := embeddedKindManifest()
	if _, err := h.AddEmbedded(embedded); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]map[string]any{
		"mod":  {"send": true, "receive": false},
		"demo": {"send": embedded.Mail.Send, "receive": embedded.Mail.Receive},
	} {
		view, err := h.Inspect(name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(view["mail"], want) {
			t.Errorf("Inspect(%s)[mail] = %#v, want %#v", name, view["mail"], want)
		}
	}
}
