package moduleapi_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// aiIdentity is the identity of the tasks module with perms as its only AI
// permissions.
func aiIdentity(perms ...string) modulehost.Identity {
	id := moduleapitest.TasksIdentity()
	id.Permissions = slices.DeleteFunc(id.Permissions, func(p string) bool {
		return p == modproto.PermAILimits || p == modproto.PermAIUsage
	})
	id.Permissions = append(id.Permissions, perms...)
	return id
}

// aiCore serves the harness over a fresh store for a module with perms.
func aiCore(t *testing.T, perms ...string) (*store.Store, modkit.Core) {
	t.Helper()
	st := storetest.Open(t)
	m := mail.New(st, time.Now, nil)
	return st, moduleapitest.NewCore(t, st, m, aiIdentity(perms...))
}

// wantCoreError checks that err is an answer of the core with status and code.
func wantCoreError(t *testing.T, name string, err error, status int, code string) *modkit.CoreError {
	t.Helper()
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != status || ce.Code != code {
		t.Fatalf("%s = %v; want %d %s", name, err, status, code)
	}
	return ce
}

func limit(id string, usd float64, values ...string) modproto.AILimit {
	return modproto.AILimit{ID: id, Label: "task_id", Values: values, LimitUSD: usd, Message: "budget of " + id, Scope: "task " + id}
}

func TestAILimitsRoute(t *testing.T) {
	t.Parallel()
	st, core := aiCore(t, modproto.PermAILimits)
	ctx := context.Background()
	limits := []modproto.AILimit{limit("t1", 1, "T-1", "T-2"), limit("t2", 2.5, "T-3")}
	if changed, err := core.SetAILimits(ctx, limits); err != nil || changed != 2 {
		t.Fatalf("first set = %d, %v; want 2", changed, err)
	}
	if changed, err := core.SetAILimits(ctx, limits); err != nil || changed != 0 {
		t.Fatalf("identical set = %d, %v; want 0", changed, err)
	}
	owners, err := ailimits.New(st).Owners()
	if err != nil || len(owners) != 1 || owners[0] != "tasks" {
		t.Fatalf("owners = %v, %v; want the caller tasks", owners, err)
	}

	bad := append([]modproto.AILimit{limit("t3", 1, "T-4")}, limit("t1", 0, "T-1"))
	ce := wantCoreError(t, "invalid limit", func() error { _, err := core.SetAILimits(ctx, bad); return err }(), 400, "invalid_argument")
	if !strings.Contains(ce.Msg, "limit_usd") {
		t.Fatalf("message %q does not name the field", ce.Msg)
	}
	hit, found, err := ailimits.New(st).Check("task_id", "T-4")
	if err != nil || found {
		t.Fatalf("a refused set stored limit t3: %v %v", hit, err)
	}

	tooMany := make([]modproto.AILimit, 10001)
	for i := range tooMany {
		tooMany[i] = limit(fmt.Sprintf("l%d", i), 1, "T-1")
	}
	_, err = core.SetAILimits(ctx, tooMany)
	wantCoreError(t, "10 001 limits", err, 400, "invalid_argument")

	if changed, err := core.SetAILimits(ctx, nil); err != nil || changed != 2 {
		t.Fatalf("empty set = %d, %v; want 2 removed", changed, err)
	}
	if owners, _ := ailimits.New(st).Owners(); len(owners) != 0 {
		t.Fatalf("an empty set left limits of %v", owners)
	}
}

// TestAILimitsBodyBound checks that the largest limit (100 000 values of 128
// bytes) fits the body bound and a body over 16 MiB is refused.
func TestAILimitsBodyBound(t *testing.T) {
	t.Parallel()
	_, core := aiCore(t, modproto.PermAILimits)
	ctx := context.Background()
	values := make([]string, 100000)
	for i := range values {
		values[i] = fmt.Sprintf("%0128d", i)
	}
	if changed, err := core.SetAILimits(ctx, []modproto.AILimit{limit("big", 1, values...)}); err != nil || changed != 1 {
		t.Fatalf("the largest limit = %d, %v", changed, err)
	}

	// The core answers a body over the bound before it reads it, so the
	// client may see the connection closed instead: the answer is read from
	// the handler directly.
	reg := modulehost.NewTokenRegistry(nil)
	a := moduleapi.New(moduleapi.Config{Tokens: reg, AI: refusingAI{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	tok, _ := reg.Mint(aiIdentity(modproto.PermAILimits))
	body := `{"limits":[{"id":"x","values":["` + strings.Repeat("v", 16<<20) + `"]}]}`
	req := httptest.NewRequest("PUT", "/api/module/v1/ai/limits", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rr := httptest.NewRecorder()
	a.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rr.Body.String(), `"too_large"`) {
		t.Fatalf("a body over 16 MiB = %d %s", rr.Code, rr.Body)
	}
}

// TestAIUsageSumBodyBound checks that a set as large as the largest limit
// (100 000 values of 128 bytes, the subtree of a budget Tasks registers)
// fits the body bound of POST ai/usage/sum and a body over 16 MiB is refused.
func TestAIUsageSumBodyBound(t *testing.T) {
	t.Parallel()
	_, core := aiCore(t, modproto.PermAIUsage)
	values := make([]string, 100000)
	for i := range values {
		values[i] = fmt.Sprintf("%0128d", i)
	}
	if sums, err := core.AIUsageSum(context.Background(), "task_id", []modproto.AIUsageSet{{ID: "big", Values: values}}); err != nil || sums["big"] != 0 {
		t.Fatalf("the largest set = %v, %v", sums, err)
	}

	reg := modulehost.NewTokenRegistry(nil)
	a := moduleapi.New(moduleapi.Config{Tokens: reg, AI: refusingAI{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	tok, _ := reg.Mint(aiIdentity(modproto.PermAIUsage))
	body := `{"label":"task_id","sets":[{"id":"x","values":["` + strings.Repeat("v", 16<<20) + `"]}]}`
	req := httptest.NewRequest("POST", "/api/module/v1/ai/usage/sum", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rr := httptest.NewRecorder()
	a.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rr.Body.String(), `"too_large"`) {
		t.Fatalf("a body over 16 MiB = %d %s", rr.Code, rr.Body)
	}
}

// refusingAI fails every call; the routes that reach it fail the test.
type refusingAI struct{}

func (refusingAI) ReplaceGuarded(string, []modproto.AILimit, func() error) (int, error) {
	return 0, errors.New("refusingAI: Replace called")
}

func (refusingAI) Sum(string, []string) (float64, error) {
	return 0, errors.New("refusingAI: Sum called")
}

func (refusingAI) UsageByLabel(modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return nil, errors.New("refusingAI: UsageByLabel called")
}

func TestAIRoutesNeedPermission(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, usageOnly := aiCore(t, modproto.PermAIUsage)
	_, err := usageOnly.SetAILimits(ctx, nil)
	wantCoreError(t, "limits without ai.limits", err, 403, "forbidden")
	_, limitsOnly := aiCore(t, modproto.PermAILimits)
	_, err = limitsOnly.AIUsageSum(ctx, "task_id", nil)
	wantCoreError(t, "sum without ai.usage", err, 403, "forbidden")
	_, err = limitsOnly.AIUsageByLabel(ctx, modproto.AIUsageQuery{Label: "task_id"})
	wantCoreError(t, "by-label without ai.usage", err, 403, "forbidden")
}

func TestAIRoutesUnavailableWithoutAI(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := moduleapi.New(moduleapi.Config{Tokens: reg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	tok, _ := reg.Mint(aiIdentity(modproto.PermAILimits, modproto.PermAIUsage))
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/module/v1/ai/limits", `{"limits":[]}`},
		{"POST", "/api/module/v1/ai/usage/sum", `{"label":"task_id","sets":[]}`},
		{"GET", "/api/module/v1/ai/usage/by-label?label=task_id", ""},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		a.ServeHTTP(rr, req)
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"unavailable"`) {
			t.Errorf("%s %s = %d %s", c.method, c.path, rr.Code, rr.Body)
		}
	}
}

// seedAIRequests records requests of T-1, T-2 and T-3 with costs whose sums
// need rounding.
func seedAIRequests(t *testing.T, st *store.Store) {
	t.Helper()
	moduleapitest.InsertAIRequests(t, st,
		aiproxy.AIRequest{Agent: "alice", Iteration: "it-1", TaskID: "T-1", EpicID: "E-1", CostUSD: 0.1234564, InputTokens: 10, OutputTokens: 5, TS: "2026-12-01T10:00:00.000000000Z"},
		aiproxy.AIRequest{Agent: "alice", Iteration: "it-2", TaskID: "T-1", EpicID: "E-1", CostUSD: 0.0000002, CacheReadTokens: 7, TS: "2026-12-02T10:00:00.000000000Z"},
		aiproxy.AIRequest{Agent: "bob", Iteration: "it-3", TaskID: "T-2", EpicID: "E-1", CostUSD: 1.0000004, OutputTokens: 3, TS: "2026-12-03T10:00:00.000000000Z"},
		aiproxy.AIRequest{Agent: "bob", Iteration: "it-4", TaskID: "T-3", CostUSD: 2, CacheWriteTokens: 1, TS: "2026-12-04T10:00:00.000000000Z"},
		aiproxy.AIRequest{Agent: "bob", Iteration: "it-5", CostUSD: 4, TS: "2026-12-04T11:00:00.000000000Z"},
	)
}

func TestAIUsageSumRoute(t *testing.T) {
	t.Parallel()
	st, core := aiCore(t, modproto.PermAIUsage)
	seedAIRequests(t, st)
	ctx := context.Background()
	sets := []modproto.AIUsageSet{
		{ID: "one", Values: []string{"T-1"}},
		{ID: "two", Values: []string{"T-1", "T-2"}},
		{ID: "empty", Values: nil},
		{ID: "unknown", Values: []string{"T-9"}},
	}
	sums, err := core.AIUsageSum(ctx, "task_id", sets)
	if err != nil {
		t.Fatal(err)
	}
	limits := ailimits.New(st)
	for _, s := range sets {
		want, err := limits.Sum("task_id", s.Values)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := sums[s.ID]; !ok || got != want {
			t.Errorf("sum of %s = %v (%v); want %v", s.ID, got, ok, want)
		}
	}
	if len(sums) != len(sets) || sums["one"] != 0.123457 || sums["empty"] != 0 {
		t.Fatalf("sums = %v", sums)
	}
	epic, err := core.AIUsageSum(ctx, "epic_id", []modproto.AIUsageSet{{ID: "e", Values: []string{"E-1"}}})
	if err != nil || epic["e"] != 1.123457 {
		t.Fatalf("epic sum = %v, %v", epic, err)
	}

	for name, c := range map[string]struct {
		label string
		sets  []modproto.AIUsageSet
	}{
		"unknown label":               {"agent", []modproto.AIUsageSet{{ID: "a", Values: []string{"x"}}}},
		"no sets of an unknown label": {"agent", nil},
		"empty id":                    {"task_id", []modproto.AIUsageSet{{ID: "", Values: []string{"x"}}}},
		"repeated id":                 {"task_id", []modproto.AIUsageSet{{ID: "a"}, {ID: "a"}}},
		"empty value":                 {"task_id", []modproto.AIUsageSet{{ID: "a", Values: []string{""}}}},
		"long value":                  {"task_id", []modproto.AIUsageSet{{ID: "a", Values: []string{strings.Repeat("v", 129)}}}},
		"1001 sets":                   {"task_id", manySets(1001)},
	} {
		_, err := core.AIUsageSum(ctx, c.label, c.sets)
		wantCoreError(t, name, err, 400, "invalid_argument")
	}
	if sums, err := core.AIUsageSum(ctx, "task_id", manySets(1000)); err != nil || len(sums) != 1000 {
		t.Fatalf("1000 sets = %d, %v", len(sums), err)
	}
}

func manySets(n int) []modproto.AIUsageSet {
	out := make([]modproto.AIUsageSet, n)
	for i := range out {
		out[i] = modproto.AIUsageSet{ID: fmt.Sprintf("s%d", i), Values: []string{fmt.Sprintf("T-%d", i)}}
	}
	return out
}

func TestAIUsageByLabelRoute(t *testing.T) {
	t.Parallel()
	st, core := aiCore(t, modproto.PermAIUsage)
	seedAIRequests(t, st)
	ctx := context.Background()
	usage := aiproxy.NewStore(st, nil)
	for name, q := range map[string]modproto.AIUsageQuery{
		"all":       {Label: "task_id"},
		"one agent": {Label: "task_id", Agent: "bob"},
		"window":    {Label: "task_id", Since: "2026-12-02T00:00:00.000000000Z", Until: "2026-12-04T00:00:00.000000000Z"},
		"empty":     {Label: "task_id", Agent: "nobody"},
	} {
		got, err := core.AIUsageByLabel(ctx, q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, err := usage.TaskUsage(aiproxy.UsageFilter{Agent: q.Agent, Since: q.Since, Until: q.Until})
		if err != nil {
			t.Fatal(err)
		}
		if got == nil || len(got) != len(want) {
			t.Fatalf("%s: %d rows %v; want %d", name, len(got), got, len(want))
		}
		for i, w := range want {
			g := got[i]
			if g.Value != w.TaskKey || g.Agent != w.Agent || g.Iterations != w.Iterations || g.Requests != w.Requests ||
				g.Tokens != w.Tokens || g.CostUSD != w.CostUSD || g.FirstTS != w.FirstTS || g.LastTS != w.LastTS {
				t.Errorf("%s: row %d = %+v; want %+v", name, i, g, w)
			}
		}
	}
	if rows, _ := core.AIUsageByLabel(ctx, modproto.AIUsageQuery{Label: "task_id"}); len(rows) != 3 {
		t.Fatalf("all rows = %+v; want 3", rows)
	}
	for _, label := range []string{"", "epic_id", "agent"} {
		_, err := core.AIUsageByLabel(ctx, modproto.AIUsageQuery{Label: label})
		wantCoreError(t, "label "+label, err, 400, "invalid_argument")
	}
}
