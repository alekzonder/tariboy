package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil/groupstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type teamRunControl struct {
	dispatch.ServiceControl
	runs chan dispatch.RunSpec
}

func (c teamRunControl) Run(spec dispatch.RunSpec) (string, error) {
	c.runs <- spec
	if spec.Name == "partial" {
		return spec.Name, fmt.Errorf("agent partial created stopped: %w", modproto.ModuleUnavailable("groups"))
	}
	if spec.Name == "broken" {
		return "", api.UserError{Code: "bad_model", Msg: "model unavailable"}
	}
	return spec.Name, nil
}

func teamClient(t *testing.T) (*modkit.Client, *agent.Store, groupproto.Services, <-chan dispatch.RunSpec) {
	t.Helper()
	p := paths.Paths{Base: t.TempDir()}
	if err := ensureBare(&image.Store{Dir: p.ImagesDir()}, time.Now); err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t)
	agents := agent.NewStore(st)
	control := teamRunControl{runs: make(chan dispatch.RunSpec, 10)}
	cctx := &dispatch.Ctx{BaseDir: p.Base, Store: st, Control: control, GroupServices: groupstest.Start(t, agents, t.TempDir())}
	cl := moduleapitest.NewComposeClient(t, moduleapi.Config{GroupServices: cctx.GroupServices, Agents: moduleapi.NewStoreReader(agents), Private: bundled.PrivateHandlers{Team: commands.TeamCallbacks{Ctx: cctx}}})
	return cl, agents, cctx.GroupServices, control.runs
}

func TestComposeTeamExportAndApply(t *testing.T) {
	t.Parallel()
	c, agents, services, runs := teamClient(t)
	ctx := t.Context()
	if out, err := c.TeamCreateGroup(ctx, modproto.TeamCreateGroupRequest{Name: "red", Lead: "lead"}); err != nil || out.Name != "red" {
		t.Fatalf("group %+v, %v", out, err)
	}
	spec := modproto.TeamAgentSpec{
		Name: "lead", Image: "bare:latest", Cwd: "/work", Harness: "codex",
		Model: "m", Effort: "high", Interactive: true, Capabilities: []string{"mail"}, TimeoutS: 123,
	}
	if err := agents.Create(agent.Agent{
		Name: spec.Name, ImageRef: spec.Image, Cwd: spec.Cwd,
		HarnessType: spec.Harness, Model: spec.Model, Effort: spec.Effort, Interactive: true,
		Capabilities: spec.Capabilities, TimeoutS: spec.TimeoutS, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	lead, err := agents.Get(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := services.Assign(ctx, "red", groupproto.Member{Name: lead.Name, Incarnation: lead.ModuleView().Incarnation}); err != nil {
		t.Fatal(err)
	}
	names, err := c.Groups(ctx)
	if err != nil || len(names) != 1 || names[0].Name != "red" {
		t.Fatalf("groups %+v %v", names, err)
	}
	members, err := c.Agents(ctx)
	if err != nil || len(members) != 1 || members[0].Name != "lead" || members[0].Group != "red" || members[0].Image != "bare:latest" {
		t.Fatalf("agents %+v %v", members, err)
	}
	snapshot, err := c.TeamSnapshot(ctx, "red")
	if err != nil || snapshot.Lead != "lead" || !reflect.DeepEqual(snapshot.Members, []modproto.TeamMember{{TeamAgentSpec: spec, Enabled: true}}) {
		t.Fatalf("snapshot %+v %v", snapshot, err)
	}

	req := modproto.TeamRunAgentRequest{TeamAgentSpec: spec, Group: "red"}
	for _, tc := range []struct{ group, image, status string }{
		{"red", "bare:latest", "reused"}, {"blue", "bare:latest", "failed"}, {"red", "bare", "failed"},
	} {
		req.Group, req.Image = tc.group, tc.image
		got, err := c.TeamRunAgent(ctx, req)
		if err != nil || got.Name != "lead" || got.Status != tc.status || (got.Status == "failed" && got.Error != "existing agent has different group or image") {
			t.Fatalf("reuse %+v %v", got, err)
		}
	}
	req.Group, req.Image, req.Name = "red", spec.Image, "broken"
	_, err = c.TeamRunAgent(ctx, req)
	checkTeamError(t, err, "bad_model")
	req.Name = "second"
	result, err := c.TeamRunAgent(ctx, req)
	if err != nil || result.Status != "created" || result.Name != "second" {
		t.Fatalf("run %+v %v", result, err)
	}
	if len(runs) != 2 || (<-runs).Name != "broken" {
		t.Fatal("unexpected agent runs")
	}
	want := dispatch.RunSpec{
		Name: "second", ImageRef: spec.Image, Group: "red", Cwd: spec.Cwd,
		Harness: spec.Harness, Model: spec.Model, Effort: spec.Effort, Interactive: true,
		Capabilities: spec.Capabilities, TimeoutS: spec.TimeoutS,
	}
	if got := <-runs; !reflect.DeepEqual(got, want) {
		t.Fatalf("run %+v, want %+v", got, want)
	}
}

func checkTeamError(t *testing.T, err error, code string) {
	t.Helper()
	var se *modproto.ServiceError
	if !errors.As(err, &se) || se.Code != code {
		t.Fatalf("error %v, want %s", err, code)
	}
}

func TestComposeTeamChecks(t *testing.T) {
	t.Parallel()
	c, _, _, runs := teamClient(t)
	ctx := t.Context()
	refs := make([]string, modproto.MaxTeamImageRefs+1)
	for i := range refs {
		refs[i] = "bare:v2"
	}
	refs[0], refs[len(refs)-1] = "bare:latest", "bare"
	availability, err := c.TeamImages(ctx, refs)
	if err != nil || len(availability) != len(refs) || !availability[0] || availability[1] || !availability[len(refs)-1] {
		t.Fatalf("availability %v %v", availability, err)
	}
	_, err = c.TeamSnapshot(ctx, "missing")
	checkTeamError(t, err, "not_found")
	_, err = c.TeamCreateGroup(ctx, modproto.TeamCreateGroupRequest{Name: "../bad"})
	checkTeamError(t, err, "bad_name")
	req := modproto.TeamRunAgentRequest{TeamAgentSpec: modproto.TeamAgentSpec{Name: "a", Image: "bare:v2"}}
	_, err = c.TeamRunAgent(ctx, req)
	checkTeamError(t, err, "image_missing")
	req.Image, req.TimeoutS = "bare", -1
	_, err = c.TeamRunAgent(ctx, req)
	checkTeamError(t, err, "bad_timeout")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	req.TimeoutS = 0
	if _, err = c.TeamRunAgent(canceled, req); !errors.Is(err, context.Canceled) || len(runs) != 0 {
		t.Fatalf("unexpected run or cancellation: %v", err)
	}
}

func TestComposeTeamLostAcknowledgement(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c := moduleapitest.Serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
		panic(http.ErrAbortHandler)
	}), "test")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := c.TeamCreateGroup(ctx, modproto.TeamCreateGroupRequest{Name: "red"})
	if !errors.Is(err, modkit.ErrComposeCallbackUnknown) || calls.Load() != 1 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}

func TestComposeTeamAssignmentInterrupted(t *testing.T) {
	t.Parallel()
	c, _, _, _ := teamClient(t)
	_, err := c.TeamRunAgent(t.Context(), modproto.TeamRunAgentRequest{TeamAgentSpec: modproto.TeamAgentSpec{Name: "partial", Image: "bare"}, Group: "red"})
	checkTeamError(t, err, "module_unavailable")
	if !strings.Contains(err.Error(), "partial created stopped") {
		t.Fatalf("missing recovery details: %v", err)
	}
}
