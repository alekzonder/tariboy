package modulehost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// iterationModule is the manifest of an embedded module tasks that declares
// hooks.
func iterationModule(hooks ...string) Manifest {
	return Manifest{Name: "tasks", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Hooks: hooks}
}

// serveIterationModule registers the embedded module tasks with the hooks of
// hooks, serves them with modkit.Serve on its socket and marks it running.
// The server ends with the test.
func serveIterationModule(t *testing.T, h *Host, hooks map[string]modkit.HookFunc) {
	t.Helper()
	env, err := h.AddEmbedded(iterationModule(slices.Sorted(maps.Keys(hooks))...))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan struct{})
	served := make(chan error, 1)
	m := &modkit.Module{Name: env.Name, Version: "1.0.0", Hooks: hooks}
	go func() {
		served <- modkit.Serve(ctx, m, nil, modkit.ServeConfig{Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token, OnListening: func() { close(listening) }})
	}()
	select {
	case <-listening:
	case err := <-served:
		cancel()
		t.Fatalf("modkit.Serve: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("modkit.Serve: %v", err)
		}
	})
	if err := h.ServeEmbedded(env.Name); err != nil {
		t.Fatal(err)
	}
}

// behaving serves both iteration hooks with behave: its error is the hook's
// answer.
func behaving(behave func(ctx context.Context) error) map[string]modkit.HookFunc {
	return map[string]modkit.HookFunc{
		modproto.HookIterationPrepare: modkit.IterationPrepareHook(
			func(ctx context.Context, _ modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error) {
				return modproto.IterationPrepareResponse{}, behave(ctx)
			}),
		modproto.HookMailTidy: modkit.MailTidyHook(
			func(ctx context.Context, _ modproto.MailTidyRequest) (modproto.MailTidyResponse, error) {
				return modproto.MailTidyResponse{}, behave(ctx)
			}),
	}
}

// iterationHookCalls are the two calls the loop makes, as one shape.
var iterationHookCalls = []struct {
	hook string
	call func(ctx context.Context, h *Host) (handled bool, err error)
}{
	{modproto.HookIterationPrepare, func(ctx context.Context, h *Host) (bool, error) {
		_, handled, err := h.PrepareIteration(ctx, modproto.IterationPrepareRequest{Agent: "bob", At: time.Now()})
		return handled, err
	}},
	{modproto.HookMailTidy, func(ctx context.Context, h *Host) (bool, error) {
		return h.TidyMail(ctx, "bob")
	}},
}

func wantProvider(t *testing.T, h *Host, hook, want string) {
	t.Helper()
	got, ok := h.HookProvider(hook)
	if got != want || ok != (want != "") {
		t.Fatalf("HookProvider(%s) = %q, %v; want %q", hook, got, ok, want)
	}
}

// The embedded module that declares a hook provides it, also with modules
// off, and also once it is stopped.
func TestHookProviderEmbedded(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		h := moduleHost(t, func(c *HostConfig) { c.ModulesOff = off })
		wantProvider(t, h, modproto.HookIterationPrepare, "")
		serveIterationModule(t, h, behaving(func(context.Context) error { return nil }))
		wantProvider(t, h, modproto.HookIterationPrepare, "tasks")
		wantProvider(t, h, modproto.HookMailTidy, "tasks")
		for _, c := range iterationHookCalls {
			if handled, err := c.call(t.Context(), h); !handled || err != nil {
				t.Fatalf("modules off %v: %s = %v, %v; want handled", off, c.hook, handled, err)
			}
		}
		h.StopEmbedded("tasks")
		wantProvider(t, h, modproto.HookIterationPrepare, "tasks")
	}
}

// An installed module provides the hook while it is enabled; disabled or
// removed, it does not.
func TestHookProviderInstalledFollowsEnableAndRemove(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.ModulesOff = true })
	src := writeModuleSource(t, `{"name":"mod","version":"1.0.0","protocol_version":2,"exec":"run.sh","hooks":["iteration.prepare","mail.tidy"]}`)
	if _, err := installCoreModule(h, src); err != nil {
		t.Fatal(err)
	}
	wantProvider(t, h, modproto.HookIterationPrepare, "mod")
	wantProvider(t, h, modproto.HookMailTidy, "mod")
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	wantProvider(t, h, modproto.HookIterationPrepare, "")
	wantProvider(t, h, modproto.HookMailTidy, "")
	if _, err := h.Enable("mod"); err != nil {
		t.Fatal(err)
	}
	wantProvider(t, h, modproto.HookIterationPrepare, "mod")
	if err := h.Remove("mod"); err != nil {
		t.Fatal(err)
	}
	wantProvider(t, h, modproto.HookIterationPrepare, "")
	wantProvider(t, h, modproto.HookMailTidy, "")
}

// A second module that declares iteration.prepare or mail.tidy is refused
// with 409 naming the hook and the module that provides it. Hooks every
// module may declare do not conflict.
func TestHookProviderIsOneModule(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.ModulesOff = true })
	if _, err := h.AddEmbedded(iterationModule(modproto.HookIterationPrepare, modproto.HookAgentExport)); err != nil {
		t.Fatal(err)
	}
	install := func(name, hook string) error {
		_, err := installCoreModule(h, writeModuleSource(t,
			fmt.Sprintf(`{"name":%q,"version":"1.0.0","protocol_version":2,"exec":"run.sh","hooks":[%q]}`, name, hook)))
		return err
	}
	ue := wantUserError(t, install("other", modproto.HookIterationPrepare), "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, modproto.HookIterationPrepare) || !strings.Contains(ue.Msg, "tasks") {
		t.Fatalf("message %q does not name the hook and the module tasks", ue.Msg)
	}
	if err := install("first", modproto.HookMailTidy); err != nil {
		t.Fatal(err)
	}
	ue = wantUserError(t, install("second", modproto.HookMailTidy), "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, modproto.HookMailTidy) || !strings.Contains(ue.Msg, "first") {
		t.Fatalf("message %q does not name the hook and the module first", ue.Msg)
	}
	if err := install("third", modproto.HookAgentExport); err != nil {
		t.Fatalf("a shared hook conflicts: %v", err)
	}
	wantProvider(t, h, modproto.HookIterationPrepare, "tasks")
	wantProvider(t, h, modproto.HookMailTidy, "first")
}

// PrepareIteration carries every field of the request to the module and every
// field of the answer back; TidyMail carries the agent.
func TestPrepareIterationHookRoundTrip(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 11, 12, 13, time.UTC)
	cases := []struct {
		name string
		req  modproto.IterationPrepareRequest
		resp modproto.IterationPrepareResponse
	}{
		{"iteration", modproto.IterationPrepareRequest{
			Agent: "bob", Iteration: "it-7", At: at, LettersKnown: true,
			Letters: []modproto.IterationLetter{
				{ID: "l1", Kind: "task.question", From: "alice", FocusKey: "T-1", Data: map[string]any{"task_key": "T-1", "n": 2.0, "urgent": true}},
				{ID: "l2", From: "user:customer"},
			},
		}, modproto.IterationPrepareResponse{
			Focus:          modproto.IterationFocus{Key: "T-1", Mode: "task"},
			LettersByFocus: true,
			Labels:         modproto.IterationLabels{TaskID: "17", EpicID: "3"},
			Slots:          map[string]string{modproto.SlotMode: "work on T-1", modproto.SlotGoal: "ship it"},
		}},
		{"dry run", modproto.IterationPrepareRequest{Agent: "bob", At: at, DryRun: true},
			modproto.IterationPrepareResponse{Focus: modproto.IterationFocus{Mode: modproto.ModeRequest}}},
	}
	for _, tc := range cases {
		h := moduleHost(t, nil)
		var gotReq modproto.IterationPrepareRequest
		var gotTidy modproto.MailTidyRequest
		serveIterationModule(t, h, map[string]modkit.HookFunc{
			modproto.HookIterationPrepare: modkit.IterationPrepareHook(
				func(_ context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error) {
					gotReq = req
					return tc.resp, nil
				}),
			modproto.HookMailTidy: modkit.MailTidyHook(
				func(_ context.Context, req modproto.MailTidyRequest) (modproto.MailTidyResponse, error) {
					gotTidy = req
					return modproto.MailTidyResponse{Closed: 2}, nil
				}),
		})
		resp, handled, err := h.PrepareIteration(t.Context(), tc.req)
		if err != nil || !handled {
			t.Fatalf("%s: PrepareIteration = %v, %v", tc.name, handled, err)
		}
		if !reflect.DeepEqual(gotReq, tc.req) {
			t.Errorf("%s: module got %+v, want %+v", tc.name, gotReq, tc.req)
		}
		if !reflect.DeepEqual(resp, tc.resp) {
			t.Errorf("%s: answer %+v, want %+v", tc.name, resp, tc.resp)
		}
		if handled, err := h.TidyMail(t.Context(), "bob"); err != nil || !handled {
			t.Fatalf("%s: TidyMail = %v, %v", tc.name, handled, err)
		}
		if gotTidy.Agent != "bob" {
			t.Errorf("%s: mail.tidy got %+v", tc.name, gotTidy)
		}
	}
}

// Without a provider neither call is handled and neither fails.
func TestIterationHooksNotProvided(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if _, err := h.AddEmbedded(iterationModule(modproto.HookAgentExport)); err != nil {
		t.Fatal(err)
	}
	resp, handled, err := h.PrepareIteration(t.Context(), modproto.IterationPrepareRequest{Agent: "bob"})
	if handled || err != nil || !reflect.DeepEqual(resp, modproto.IterationPrepareResponse{}) {
		t.Fatalf("PrepareIteration = %+v, %v, %v; want not handled", resp, handled, err)
	}
	if handled, err := h.TidyMail(t.Context(), "bob"); handled || err != nil {
		t.Fatalf("TidyMail = %v, %v; want not handled", handled, err)
	}
}

// An error answer of the module is an error naming the hook, the module and
// the module's message.
func TestIterationHooksModuleError(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	serveIterationModule(t, h, behaving(func(context.Context) error {
		return modkit.Error{Status: http.StatusConflict, Code: "x", Msg: "boom"}
	}))
	for _, c := range iterationHookCalls {
		handled, err := c.call(t.Context(), h)
		if !handled || err == nil {
			t.Fatalf("%s = %v, %v; want handled with an error", c.hook, handled, err)
		}
		for _, want := range []string{"hook " + c.hook, "module tasks", "boom"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not contain %q", c.hook, err, want)
			}
		}
	}
}

// A module that does not answer within the hook's limit gives an error.
func TestIterationHooksTimeLimit(t *testing.T) {
	t.Parallel()
	limit := 50 * time.Millisecond
	h := moduleHost(t, func(c *HostConfig) {
		c.hookLimits = map[string]time.Duration{modproto.HookIterationPrepare: limit, modproto.HookMailTidy: limit}
	})
	serveIterationModule(t, h, behaving(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}))
	for _, c := range iterationHookCalls {
		start := time.Now()
		handled, err := c.call(t.Context(), h)
		if !handled || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "hook "+c.hook) {
			t.Fatalf("%s = %v, %v; want handled with the deadline error", c.hook, handled, err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("%s took %v with a limit of %v", c.hook, elapsed, limit)
		}
	}
}

// A cancelled context ends the call promptly, well before the hook's limit.
func TestIterationHooksCancelledContext(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	started := make(chan struct{}, 1)
	serveIterationModule(t, h, behaving(func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}))
	for _, c := range iterationHookCalls {
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			<-started
			cancel()
		}()
		start := time.Now()
		handled, err := c.call(ctx, h)
		cancel()
		if !handled || !errors.Is(err, context.Canceled) {
			t.Fatalf("%s = %v, %v; want handled with context.Canceled", c.hook, handled, err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("%s took %v after the cancel", c.hook, elapsed)
		}
	}
}

// A provider that is not running, not yet served or stopped, gives
// ErrNotRunning, handled.
func TestIterationHooksProviderNotRunning(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if _, err := h.AddEmbedded(iterationModule(modproto.HookIterationPrepare, modproto.HookMailTidy)); err != nil {
		t.Fatal(err)
	}
	stopped := moduleHost(t, nil)
	serveIterationModule(t, stopped, behaving(func(context.Context) error { return nil }))
	stopped.StopEmbedded("tasks")
	for name, host := range map[string]*Host{"registered": h, "stopped": stopped} {
		for _, c := range iterationHookCalls {
			handled, err := c.call(t.Context(), host)
			if !handled || !errors.Is(err, ErrNotRunning) || !strings.Contains(err.Error(), "module tasks hook "+c.hook) {
				t.Fatalf("%s: %s = %v, %v; want handled with ErrNotRunning", name, c.hook, handled, err)
			}
		}
	}
}
