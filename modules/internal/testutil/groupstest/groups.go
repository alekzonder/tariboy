// Package groupstest runs the real Groups module against isolated host fixtures.
package groupstest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/groupproto"
	provider "github.com/alekzonder/tariboy/internal/modules/groups"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type registry struct {
	modkit.Core
	agents *agent.Store
}

func (r registry) Agents(context.Context) ([]protocol.AgentView, error) {
	list, err := r.agents.List()
	views := make([]protocol.AgentView, 0, len(list))
	for _, a := range list {
		views = append(views, a.ModuleView())
	}
	return views, err
}

func Start(t testing.TB, agents *agent.Store, dir string) groupproto.Services {
	t.Helper()
	m := provider.New("1.2.3")
	handler := m.Handler()
	done := make(chan error, 1)
	go func() { done <- m.Start(t.Context(), modkit.Env{Core: registry{agents: agents}, Workdir: dir}) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client := groups.NewClient(func(ctx context.Context, module, service string, in, out any) error {
		body, err := json.Marshal(in)
		if err != nil {
			return err
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequestWithContext(ctx, "POST", "/services/"+service, bytes.NewReader(body)))
		if rr.Code != 200 {
			return protocol.DecodeServiceError(rr.Body.Bytes(), rr.Code)
		}
		return protocol.DecodeServiceResult(rr.Body.Bytes(), out)
	})
	if !testutil.WaitFor(5*time.Second, func() bool { _, err := client.Snapshot(t.Context()); return err == nil }) {
		t.Fatal("Groups unavailable")
	}
	return client
}
