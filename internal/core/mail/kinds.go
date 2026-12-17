package mail

import (
	"net/http"
	"regexp"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// KindRules answers for the letter kinds that modules own.
type KindRules interface {
	MailKindRule(kind string) (modproto.MailKind, bool)
}

// SetKindRules wires the rules of the letter kinds modules own. Without it no
// kind has a reply rule or a prompt hint.
func (m *Mail) SetKindRules(r KindRules) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.kindRules = r
}

// kindRule returns the rule of kind, or false without a rule set or a rule.
func (m *Mail) kindRule(kind string) (modproto.MailKind, bool) {
	m.hookMu.RLock()
	r := m.kindRules
	m.hookMu.RUnlock()
	if r == nil {
		return modproto.MailKind{}, false
	}
	return r.MailKindRule(kind)
}

// RefusalFor returns the error a reply to l is refused with, or nil.
func (m *Mail) RefusalFor(l Letter) error {
	rule, ok := m.kindRule(l.Kind)
	if !ok || rule.Reply == nil || rule.Reply.Refuse == nil {
		return nil
	}
	msg, _ := renderKindText(rule.Reply.Refuse.Message, l)
	return &Error{Status: http.StatusConflict, Code: rule.Reply.Refuse.Code, Msg: msg}
}

// PromptHint returns the hint line of l, or "" when its kind has none or a
// {data.*} placeholder of the hint is empty in l. The line is OneLine: a data
// value with a line break cannot leave it.
func (m *Mail) PromptHint(l Letter) string {
	rule, ok := m.kindRule(l.Kind)
	if !ok || rule.PromptHint == "" {
		return ""
	}
	hint, complete := renderKindText(rule.PromptHint, l)
	if !complete {
		return ""
	}
	return OneLine(hint)
}

// kindPlaceholder matches the placeholders a refusal message and a prompt
// hint may carry: {letter.id} and {data.<name>}.
var kindPlaceholder = regexp.MustCompile(`\{(letter\.id|data\.[a-z][a-z0-9_]*)\}`)

// renderKindText replaces the placeholders of text with the values of l:
// {letter.id} with its id, {data.<name>} with the string value of that data
// field, or "" when it is absent or not a string. complete is false when a
// {data.*} placeholder rendered empty.
func renderKindText(text string, l Letter) (out string, complete bool) {
	complete = true
	out = kindPlaceholder.ReplaceAllStringFunc(text, func(p string) string {
		name := p[1 : len(p)-1]
		if name == "letter.id" {
			return l.ID
		}
		v, _ := l.Data[name[len("data."):]].(string)
		if v == "" {
			complete = false
		}
		return v
	})
	return out, complete
}
