package modulehost

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
		if !strings.Contains(ue.Msg, tc.want) || !strings.Contains(ue.Msg, "module first") {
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
		if !strings.Contains(ue.Msg, tc.want) || !strings.Contains(ue.Msg, "module demo already") {
			t.Errorf("message %q does not name %s and the embedded module", ue.Msg, tc.want)
		}
	}
	rule, ok := h.MailKindRule("task.question")
	if !ok || rule.PromptHint != "embedded hint" {
		t.Fatalf("MailKindRule of the embedded module = %+v, %v", rule, ok)
	}
	for kind, want := range map[string]string{"task.question": "demo", "budget.warn": CoreKindOwner, "ticket.closed": ""} {
		if owner, ok := h.MailKindOwner(kind); owner != want || ok != (want != "") {
			t.Errorf("MailKindOwner(%s) = %q, %v; want %q", kind, owner, ok, want)
		}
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
	if owner, ok := h.MailKindOwner("task.question"); !ok || owner != "mod" {
		t.Fatalf("MailKindOwner = %q, %v; want mod", owner, ok)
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
	if owner, ok := h.MailKindOwner("task.question"); ok {
		t.Fatalf("MailKindOwner after Disable = %q", owner)
	}
	if _, err := h.Enable("mod"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.MailKindRule("task.question"); !ok {
		t.Fatal("no rule after Enable")
	}
}

// mailKindRuleWithin calls MailKindRule and fails the test when it does not
// answer within a few seconds.
func mailKindRuleWithin(t *testing.T, h *Host, kind string) (modproto.MailKind, bool) {
	t.Helper()
	type answer struct {
		rule modproto.MailKind
		ok   bool
	}
	done := make(chan answer, 1)
	go func() {
		rule, ok := h.MailKindRule(kind)
		done <- answer{rule, ok}
	}()
	select {
	case a := <-done:
		return a.rule, a.ok
	case <-time.After(3 * time.Second):
		t.Fatalf("MailKindRule(%q) did not answer", kind)
		return modproto.MailKind{}, false
	}
}

// MailKindRule answers from memory: neither a transaction that holds the
// single write connection nor a package directory gone from disk keeps it from
// answering. The mail service calls it for every reply and every prompt letter.
func TestMailKindRuleAnswersWithoutStoreOrDisk(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("mod", "1.0.0", "task.question", ""))); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(h.versionDir("mod", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	tx, err := ps.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// The rollback runs after the check, so a call that waits for the
	// connection is released before the test ends.
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE modules SET state = state WHERE name = 'mod'`); err != nil {
		t.Fatal(err)
	}
	if _, ok := mailKindRuleWithin(t, h, "task.question"); !ok {
		t.Fatal("no rule while the store is busy and the package is gone")
	}
}

// The rule follows the module set: an upgrade that changes or drops a kind, a
// removal, and a host built over an existing store (a daemon restart).
func TestMailKindRuleFollowsUpgradeRemoveAndRestart(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	install := func(version, kind string) {
		t.Helper()
		if _, err := h.Install(writeModuleSource(t, kindModuleJSON("mod", version, kind, ""))); err != nil {
			t.Fatal(err)
		}
	}
	has := func(host *Host, kind string) bool {
		_, ok := host.MailKindRule(kind)
		return ok
	}
	install("1.0.0", "ticket.question")
	if !has(h, "ticket.question") {
		t.Fatal("no rule after install")
	}
	if !has(reopenHost(t, h), "ticket.question") {
		t.Fatal("no rule on a host built over the existing store")
	}
	install("1.1.0", "ticket.asked")
	if has(h, "ticket.question") || !has(h, "ticket.asked") {
		t.Fatal("the upgrade that changed the kind is not followed")
	}
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	if has(reopenHost(t, h), "ticket.asked") {
		t.Fatal("a restarted host answers for a disabled module")
	}
	if _, err := h.Enable("mod"); err != nil {
		t.Fatal(err)
	}
	install("1.2.0", "")
	if has(h, "ticket.asked") {
		t.Fatal("the upgrade that dropped the kind is not followed")
	}
	install("1.3.0", "ticket.asked")
	if err := h.Remove("mod"); err != nil {
		t.Fatal(err)
	}
	if has(h, "ticket.asked") {
		t.Fatal("a rule after Remove")
	}
}

// A rebuild that cannot read one module's manifest keeps the rules of the
// others.
func TestMailKindRuleRebuildSkipsAnUnreadableManifest(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	for _, src := range []string{
		kindModuleJSON("broken", "1.0.0", "ticket.broken", ""),
		kindModuleJSON("good", "1.0.0", "ticket.good", ""),
	} {
		if _, err := h.Install(writeModuleSource(t, src)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(h.versionDir("broken", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("third", "1.0.0", "ticket.third", ""))); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]bool{"ticket.broken": false, "ticket.good": true, "ticket.third": true} {
		if _, ok := h.MailKindRule(kind); ok != want {
			t.Errorf("MailKindRule(%s) ok = %v, want %v", kind, ok, want)
		}
	}
}

// AddEmbedded makes the embedded module's rules answer, and they win over an
// installed module that declares the same kind.
func TestMailKindRuleOfAddedEmbeddedModuleWins(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.Runner = nameRunner{} })
	if _, ok := h.MailKindRule("task.question"); ok {
		t.Fatal("a rule before any module")
	}
	if _, err := h.Install(writeModuleSource(t, kindModuleJSON("mod", "1.0.0", "task.question", ""))); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AddEmbedded(embeddedKindManifest()); err != nil {
		t.Fatal(err)
	}
	if rule, ok := h.MailKindRule("task.question"); !ok || rule.PromptHint != "embedded hint" {
		t.Fatalf("MailKindRule = %+v, %v; want the embedded module's rule", rule, ok)
	}
	if rule, ok := reopenHost(t, h).MailKindRule("task.question"); !ok || rule.PromptHint == "embedded hint" {
		t.Fatalf("a new host without the embedded module = %+v, %v; want the installed module's rule", rule, ok)
	}
}

// TestInspectShowsOnlyTheMailFlags: the inspect view of a module that owns
// kinds and schemes carries the send and receive flags of its mail section
// and nothing else (module.inspect returns ModuleMail, which has only those).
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
