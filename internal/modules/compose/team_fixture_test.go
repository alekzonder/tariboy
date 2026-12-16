package compose

import (
	"context"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/teamportable"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type testTeamCore struct {
	moduleapi.AgentReader
	create func() error
	run    func(modproto.TeamRunAgentRequest) error
}

func (c testTeamCore) ListAgents() ([]modproto.AgentView, error) {
	return []modproto.AgentView{{Name: "lead1", Incarnation: "lead-id", Image: "worker:latest"}, {Name: "dev1", Image: "worker:latest"}}, nil
}

func (c testTeamCore) TeamSnapshot(_ context.Context, req modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
	if req.Name == "missing" {
		return modproto.TeamSnapshotResult{}, &modproto.ServiceError{Code: "not_found", Status: 404, Msg: "group missing"}
	}
	return modproto.TeamSnapshotResult{Lead: "lead1", Members: []modproto.TeamMember{{TeamAgentSpec: modproto.TeamAgentSpec{Name: "lead1", Image: "worker:latest", Harness: "codex", Cwd: "/work"}}}}, nil
}

func (c testTeamCore) TeamImages(_ context.Context, req modproto.TeamImagesRequest) (modproto.TeamImagesResult, error) {
	var out modproto.TeamImagesResult
	for _, ref := range req.Refs {
		out.Available = append(out.Available, ref == "worker:latest")
	}
	return out, nil
}

func (c testTeamCore) TeamCreateGroup(_ context.Context, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
	if c.create != nil {
		if err := c.create(); err != nil {
			return modproto.TeamCreateGroupResult{}, &modproto.ServiceError{Code: "create_failed", Status: 400, Msg: err.Error()}
		}
	}
	return modproto.TeamCreateGroupResult{Name: req.Name}, nil
}

func (c testTeamCore) TeamRunAgent(_ context.Context, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
	if c.run != nil {
		if err := c.run(req); err != nil {
			return modproto.TeamRunAgentResult{}, err
		}
	}
	status := "created"
	if req.Name == "lead1" {
		status = "reused"
	}
	return modproto.TeamRunAgentResult{Name: req.Name, Status: status}, nil
}

func (c testTeamCore) client(t *testing.T) *modkit.Client {
	t.Helper()
	return moduleapitest.NewComposeClient(t, moduleapi.Config{Agents: c, GroupServices: testutil.GroupSnapshot(groupproto.Group{Name: "crew", Members: []groupproto.Member{{Name: "lead1", Incarnation: "lead-id"}}}), Private: bundled.PrivateHandlers{Team: c}})
}

func teamFixture(t *testing.T) *state {
	t.Helper()
	return &state{ctx: t.Context(), core: testTeamCore{}.client(t), imports: teamportable.Service{StagingRoot: t.TempDir()}}
}

func isCode(err error, code string) bool {
	var e modkit.Error
	return errors.As(err, &e) && e.Code == code
}
