package plugins

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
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

// CheckAgentRemoval asks every enabled module that declares
// agent.remove.check — the embedded modules included, in module-name order —
// whether agent may be removed or purged in mode. Every provider is called,
// even after one refuses or is down: a refusal never stops the remaining
// read-only checks. When all answer, the first refusal by provider order is
// the answer. Any down or unreachable provider (not running, or its hook
// call fails) makes the whole check fail closed with a 503
// module_unavailable naming that provider, taking precedence over any
// refusal. With no provider the removal is allowed.
func (h *Host) CheckAgentRemoval(ctx context.Context, agent, mode string) (modproto.AgentRemoveCheckResponse, error) {
	limit := modproto.AgentRemoveCheckTimeout
	if d, ok := h.cfg.hookLimits[modproto.HookAgentRemoveCheck]; ok {
		limit = d
	}
	req := modproto.AgentRemoveCheckRequest{Agent: agent, Mode: mode}
	var (
		firstRefusal *modproto.AgentRemoveCheckResponse
		down         string
	)
	for _, m := range h.Modules() {
		if !m.Enabled || !m.Manifest.HasHook(modproto.HookAgentRemoveCheck) {
			continue
		}
		if !m.Running {
			if down == "" {
				down = m.Name
			}
			continue
		}
		var resp modproto.AgentRemoveCheckResponse
		if err := h.hookContext(ctx, m.Name, modproto.HookAgentRemoveCheck, req, &resp, limit); err != nil {
			if down == "" {
				down = m.Name
			}
			continue
		}
		if !resp.Allow && firstRefusal == nil {
			r := resp
			firstRefusal = &r
		}
	}
	if down != "" {
		return modproto.AgentRemoveCheckResponse{}, api.UserError{Status: http.StatusServiceUnavailable,
			Code: modproto.CodeModuleUnavailable, Msg: fmt.Sprintf("module %s is unavailable", down)}
	}
	if firstRefusal != nil {
		return *firstRefusal, nil
	}
	return modproto.AgentRemoveCheckResponse{Allow: true}, nil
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
