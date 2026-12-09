package plugins

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// singleProviderHooks are the hooks at most one module declares: the core
// calls them on that module only, so their answers never need merging.
// checkCapabilities refuses a second module that declares one of them.
var singleProviderHooks = []string{modproto.HookIterationPrepare, modproto.HookMailTidy}

// oneProviderHooks returns the hooks of singleProviderHooks that m declares.
func oneProviderHooks(m Manifest) []string {
	var out []string
	for _, hook := range m.Hooks {
		if slices.Contains(singleProviderHooks, hook) {
			out = append(out, hook)
		}
	}
	return out
}

// HookProvider is the module that provides hook name: an embedded module, or
// an installed and enabled one, whose manifest declares it. It answers only
// for the one-provider hooks iteration.prepare and mail.tidy. A provider need
// not be running: a call to it then gives ErrNotRunning. Like MailKindOwner it
// reads only the in-memory snapshot, never the store, so a disabled or
// removed module stops being the provider as soon as the change is made.
func (h *Host) HookProvider(name string) (module string, ok bool) {
	snap := h.mailKinds.snap.Load()
	if snap == nil {
		return "", false
	}
	module, ok = snap.hooks[name]
	return module, ok
}

// PrepareIteration calls iteration.prepare. handled is false when no module
// provides the hook. The call is bounded by ctx and IterationPrepareTimeout.
func (h *Host) PrepareIteration(ctx context.Context, req modproto.IterationPrepareRequest) (resp modproto.IterationPrepareResponse, handled bool, err error) {
	handled, err = h.callProvidedHook(ctx, modproto.HookIterationPrepare, modproto.IterationPrepareTimeout, req, &resp)
	return resp, handled, err
}

// TidyMail calls mail.tidy, bounded by ctx and MailTidyTimeout. handled is
// false when no module provides the hook.
func (h *Host) TidyMail(ctx context.Context, agent string) (handled bool, err error) {
	var resp modproto.MailTidyResponse
	return h.callProvidedHook(ctx, modproto.HookMailTidy, modproto.MailTidyTimeout, modproto.MailTidyRequest{Agent: agent}, &resp)
}

// callProvidedHook calls the one-provider hook name on its provider, bounded
// by ctx and limit (or the test seam's limit). An error names the module and
// the hook; a provider that is not running gives ErrNotRunning.
func (h *Host) callProvidedHook(ctx context.Context, name string, limit time.Duration, in, out any) (handled bool, err error) {
	module, ok := h.HookProvider(name)
	if !ok {
		return false, nil
	}
	if d, ok := h.cfg.hookLimits[name]; ok {
		limit = d
	}
	if err := h.hookContext(ctx, module, name, in, out, limit); err != nil {
		return true, fmt.Errorf("module %s hook %s: %w", module, name, err)
	}
	return true, nil
}
