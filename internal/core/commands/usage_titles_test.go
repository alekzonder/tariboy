package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func wireUsageTitles(t *testing.T, c *dispatch.Ctx, titles taskproto.TaskTitles) taskproto.Services {
	t.Helper()
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Titles: titles})
	manifest := tasksModuleManifest(t, m.FullManifest())
	manifest.State.ServiceLife, manifest.State.TrustedService = t.Context().Done(), true
	gw := tasksModuleGateway(t, dispatch.New(), manifest, m.Handler())
	c.UsageTitles = bundled.UsageTitles(gw.CallBundledService)
	return taskproto.Services{Call: gw.CallBundledService}
}

type usageTitleProvider func(context.Context, taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error)

func (f usageTitleProvider) TaskTitles(ctx context.Context, req taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error) {
	return f(ctx, req)
}

func TestAgentUsageTitlesKeepSuccessfulBatches(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	ap := aiproxy.NewStore(c.Store, nil)
	keys := make([]string, 501)
	for i := len(keys) - 1; i >= 0; i-- {
		key := fmt.Sprintf("USE-%03d", i)
		keys[i] = key
		if err := ap.Insert(aiproxy.AIRequest{ID: key, Agent: "alice", TaskID: key,
			TS: usageFixedDay.Format(time.RFC3339Nano), Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	var calls []taskproto.TaskTitlesRequest
	wireUsageTitles(t, c, usageTitleProvider(func(_ context.Context, req taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error) {
		calls = append(calls, req)
		if len(calls) == 2 {
			return taskproto.TaskTitlesResponse{}, &tasks.Error{
				Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "tasks module unavailable",
			}
		}
		titles := map[string]string{keys[500]: "Title outside this batch"}
		for _, key := range req.Keys {
			titles[key] = "Title " + key
		}
		return taskproto.TaskTitlesResponse{Titles: titles}, nil
	}))

	res, err := h(t, "agent.usage")(c, registry.Params{"name": "alice", "group_by": "task"})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !slices.Equal(calls[0].Keys, keys[:500]) || !slices.Equal(calls[1].Keys, keys[500:]) {
		t.Fatalf("title calls = %+v, want sorted batches of 500 and 1 keys", calls)
	}
	if calls[0].Agent != "alice" || calls[1].Agent != "alice" {
		t.Fatalf("title call agents = %q, %q, want alice", calls[0].Agent, calls[1].Agent)
	}
	byKey := agentUsageRowsByKey(res.(AgentUsage).Rows)
	for _, key := range keys[:500] {
		if row := byKey[key]; row == nil || row.Title != "Title "+key {
			t.Errorf("successful key %s row = %+v", key, row)
		}
	}
	if row := byKey[keys[500]]; row == nil || row.Title != keys[500] {
		t.Errorf("failed batch key row = %+v, want bare %s", row, keys[500])
	}
}

func TestAgentUsageTitlesSkipOtherGroupsAndEmptyKeys(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	ap := aiproxy.NewStore(c.Store, nil)
	for _, row := range []aiproxy.AIRequest{
		{ID: "tagged", Agent: "alice", Iteration: "it-1", Model: "model", TaskID: "USE-1", EpicID: "USE-2",
			TS: usageFixedDay.Format(time.RFC3339Nano), Status: "ok"},
		{ID: "untagged", Agent: "alice", Iteration: "it-2", Model: "model",
			TS: usageFixedDay.Add(time.Hour).Format(time.RFC3339Nano), Status: "ok"},
	} {
		if err := ap.Insert(row); err != nil {
			t.Fatal(err)
		}
	}
	wireUsageTitles(t, c, usageTitleProvider(func(_ context.Context, req taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error) {
		t.Errorf("unexpected title call for %+v", req)
		return taskproto.TaskTitlesResponse{}, nil
	}))
	for _, group := range []string{"iteration", "model", "task", "epic"} {
		params := registry.Params{"name": "alice", "group_by": group}
		if group == "task" || group == "epic" {
			params["since"] = usageFixedDay.Add(time.Hour).Format(time.RFC3339Nano)
		}
		res, err := h(t, "agent.usage")(c, params)
		if err != nil {
			t.Fatal(err)
		}
		rows := res.(AgentUsage).Rows
		if group == "task" || group == "epic" {
			if len(rows) != 1 || rows[0].Key != "untagged" || rows[0].Title != "untagged" {
				t.Errorf("%s rows = %+v, want untagged", group, rows)
			}
		}
	}

	called := false
	c.UsageTitles = bundled.UsageTitles(func(_ context.Context, _, _ string, _, out any) error {
		called = true
		out.(*taskproto.TaskTitlesResponse).Titles = map[string]string{"USE-1": "partial result"}
		return errors.New("invalid service result")
	})
	res, err := h(t, "agent.usage")(c, registry.Params{"name": "alice", "group_by": "task"})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("expected a title lookup")
	}
	if row := agentUsageRowsByKey(res.(AgentUsage).Rows)["USE-1"]; row == nil || row.Title != "USE-1" {
		t.Fatalf("task row after title protocol error = %+v, want bare USE-1", row)
	}
}

func TestTaskTitlesRouteRejectsOversizedBatch(t *testing.T) {
	t.Parallel()
	c := &dispatch.Ctx{}
	services := wireUsageTitles(t, c, &tasks.Service{})
	_, err := services.TaskTitles(t.Context(), taskproto.TaskTitlesRequest{Agent: "alice", Keys: make([]string, 501)})
	if status, code, _, _, ok := api.ErrorResponse(err); !ok || status != http.StatusBadRequest || code != "bad_request" {
		t.Fatalf("oversized batch service error = %v, want 400 bad_request", err)
	}
}

func TestAgentUsageCancelledBeforeTitleLookup(t *testing.T) {
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := aiproxy.NewStore(c.Store, nil).Insert(aiproxy.AIRequest{ID: "one", Agent: "alice", TaskID: "USE-1",
		TS: usageFixedDay.Format(time.RFC3339Nano), Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	c.UsageTitles = func(context.Context, string, []string) map[string]string {
		t.Fatal("looked up titles after cancellation")
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := registry.Call(c, ctx, agentUsage(), registry.Params{"name": "alice", "group_by": "task"})
	if err != nil {
		t.Fatal(err)
	}
}
