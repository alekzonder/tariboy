package plugins

import "github.com/alekzonder/tariboy/internal/modproto"

// MailKindRule returns the rule a running or enabled module declares for kind:
// the mail.kinds entry of an embedded module, or else of an installed and
// enabled protocol 2 module. ok is false when no such module declares kind.
// The rules are read from the manifests on every call; nothing stores them.
// An embedded module answers first: it is part of the core, and an installed
// module that declares the same kind could only predate it.
func (h *Host) MailKindRule(kind string) (modproto.MailKind, bool) {
	for _, e := range h.embeddedModules() {
		if k, ok := e.manifest.Mail.kind(kind); ok {
			return k, true
		}
	}
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("mail kind rule: list modules", "kind", kind, "err", err)
		return modproto.MailKind{}, false
	}
	for _, rec := range recs {
		if !rec.Enabled || h.isEmbedded(rec.Name) {
			continue
		}
		m, ok := h.moduleManifest(rec)
		if !ok {
			continue
		}
		if k, ok := m.Mail.kind(kind); ok {
			return k, true
		}
	}
	return modproto.MailKind{}, false
}

// kind returns the mail.kinds entry of kind.
func (c MailCaps) kind(kind string) (modproto.MailKind, bool) {
	for _, k := range c.Kinds {
		if k.Kind == kind {
			return k, true
		}
	}
	return modproto.MailKind{}, false
}
