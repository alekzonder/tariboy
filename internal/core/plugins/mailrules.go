package plugins

import (
	"fmt"
	"slices"
	"sync/atomic"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// mailKindSnapshot is the immutable set of kind rules and hook providers the
// host answers from. gen orders the rebuilds: a rebuild publishes only over an
// older snapshot.
type mailKindSnapshot struct {
	gen   uint64
	kinds map[string]modproto.MailKind
	// owners is the module whose rule kinds holds, per kind.
	owners map[string]string
	// hooks is the module that provides each one-provider hook
	// (HookProvider), per hook.
	hooks map[string]string
}

// mailKinds is the kind rules of the host: the snapshot MailKindRule reads
// and the generation counter of its rebuilds. It takes no lock.
type mailKinds struct {
	gen  atomic.Uint64
	snap atomic.Pointer[mailKindSnapshot]
}

// MailKindRule returns the mail.kinds entry for kind of a registered embedded
// module (running, down or stopped by StopEmbedded) or, when none declares it,
// of an installed and enabled protocol 2 module. ok is false when no such
// module declares kind. An embedded module wins: it is part of the core, and
// an installed module that declares the same kind could only predate it.
//
// It answers from an in-memory snapshot of the manifests and touches neither
// the store nor the disk, so any goroutine may call it, also one that holds a
// transaction. The snapshot is rebuilt whenever the module set changes; no
// table stores it.
func (h *Host) MailKindRule(kind string) (modproto.MailKind, bool) {
	snap := h.mailKinds.snap.Load()
	if snap == nil {
		return modproto.MailKind{}, false
	}
	k, ok := snap.kinds[kind]
	return k, ok
}

// CoreKindOwner is the owner MailKindOwner names for one of CoreMailKinds.
const CoreKindOwner = "core"

// MailKindOwner returns the module whose mail.kinds rule MailKindRule answers
// for kind, and CoreKindOwner for one of CoreMailKinds. ok is false for a
// kind nobody declares. Like MailKindRule it reads only the in-memory
// snapshot, never the store: the mail path may hold the write connection.
func (h *Host) MailKindOwner(kind string) (module string, ok bool) {
	if slices.Contains(CoreMailKinds, kind) {
		return CoreKindOwner, true
	}
	snap := h.mailKinds.snap.Load()
	if snap == nil {
		return "", false
	}
	module, ok = snap.owners[kind]
	return module, ok
}

// CheckSendKind refuses a letter of kind that sender, a module or plugin
// (role "module" or "plugin"), sends through the module or plugin API when
// another module or the core owns kind (owner, such as Host.MailKindOwner).
// Its own kind, a kind nobody declares and an empty kind pass, and so does
// every kind when owner is nil.
func CheckSendKind(owner func(kind string) (string, bool), role, sender, kind string) error {
	if owner == nil || kind == "" {
		return nil
	}
	o, ok := owner(kind)
	switch {
	case !ok:
		return nil
	case slices.Contains(CoreMailKinds, kind):
		o = "the core" // also against a module named core
	case o == sender:
		return nil
	}
	return fmt.Errorf("%s %s may not send letters of kind %s: it belongs to %s", role, sender, kind, o)
}

// rebuildMailKinds reads the kind rules and the one-provider hooks of the
// enabled installed modules and the registered embedded modules again and
// publishes them. The caller holds
// no host lock. A manifest that cannot be read is logged and skipped; a store
// that cannot be listed keeps the previous snapshot.
func (h *Host) rebuildMailKinds() {
	if h.cfg.Store == nil {
		return
	}
	gen := h.mailKinds.gen.Add(1)
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("mail kind rules not rebuilt: list modules", "err", err)
		return
	}
	kinds, owners, hooks := map[string]modproto.MailKind{}, map[string]string{}, map[string]string{}
	for _, rec := range recs {
		if !rec.Enabled || !h.hasModuleDeclaration(rec) {
			continue
		}
		m, err := h.declaredManifest(rec)
		if err != nil {
			h.cfg.Log.Warn("module manifest unreadable", "plugin", rec.Name, "err", err)
			continue
		}
		for _, k := range m.Mail.Kinds {
			if _, taken := kinds[k.Kind]; !taken {
				kinds[k.Kind], owners[k.Kind] = k, rec.Name
			}
		}
		if h.supervisedUnavailable(rec.Name) {
			continue
		}
		for _, hook := range oneProviderHooks(m) {
			if _, taken := hooks[hook]; !taken {
				hooks[hook] = rec.Name
			}
		}
	}
	for _, e := range h.embeddedModules() {
		for _, k := range e.manifest.Mail.Kinds {
			kinds[k.Kind], owners[k.Kind] = k, e.manifest.Name
		}
		for _, hook := range oneProviderHooks(e.manifest) {
			hooks[hook] = e.manifest.Name
		}
	}
	h.mailKinds.publish(&mailKindSnapshot{gen: gen, kinds: kinds, owners: owners, hooks: hooks})
}

// publish stores next unless a rebuild that began later already published:
// that one read the module set after every change next saw.
func (mk *mailKinds) publish(next *mailKindSnapshot) {
	for {
		cur := mk.snap.Load()
		if cur != nil && cur.gen > next.gen {
			return
		}
		if mk.snap.CompareAndSwap(cur, next) {
			return
		}
	}
}
