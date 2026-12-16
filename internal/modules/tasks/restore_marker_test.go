package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/backup"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type markerProbe func(modproto.ImportRequest)

func (markerProbe) Export(string) (map[string]json.RawMessage, error) {
	return map[string]json.RawMessage{privateModule: json.RawMessage(`{}`)}, nil
}

func (markerProbe) Available(name string) bool { return name == privateModule }

func (p markerProbe) Import(_ string, req modproto.ImportRequest) error {
	p(req)
	return nil
}

// Sequential because the private fixture sets environment variables.
func TestRestoreMarkerIdentity(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed("INSERT INTO agents(name,image_ref,goal_enabled) VALUES ('source','basic:latest',1)")
	var pause atomic.Bool
	captured, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	h.project = func(rows []modproto.AgentView) ([]modproto.AgentView, error) {
		if pause.Swap(false) {
			close(captured)
			<-resume
		}
		return rows, nil
	}
	_, client := h.transitionRuntime()
	ctx := t.Context()
	as := agent.NewStore(h.core)
	dir := t.TempDir()
	delayed := make(chan []modproto.AgentView, 1)
	var previous string
	for _, baseline := range []uint64{0, 1<<53 + 1} {
		var archive bytes.Buffer
		if _, err := h.core.DB.Exec("UPDATE agents SET goal_config_revision=? WHERE name='source'", baseline); err != nil {
			t.Fatal(err)
		}
		probe := markerProbe(func(req modproto.ImportRequest) {
			id := h.identity("copy")
			if req.Agent != "copy" || req.OldName != "source" || id == previous || req.Incarnation != id {
				t.Errorf("import = %+v, want new copy %s", req, id)
			}
			if h.refs.RestoreRevision("copy", previous) != nil {
				t.Error("reservation visible under a different incarnation")
			}
			for change := range 3 {
				if change > 0 {
					a, err := as.Get("copy")
					if err != nil {
						t.Fatal(err)
					}
					a.GoalEnabled = !a.GoalEnabled
					if err := as.Update(a); err != nil {
						t.Fatal(err)
					}
				}
				one, err := client.Agent(ctx, "copy")
				if err != nil {
					t.Fatal(err)
				}
				all, err := client.Agents(ctx)
				if err != nil || len(all) != 2 {
					t.Fatalf("agents=%+v, %v", all, err)
				}
				if all[1].Name != "source" || all[1].RestoreRevision != nil {
					t.Fatalf("marked unrelated agent: %+v", all[1])
				}
				for _, view := range []modproto.AgentView{one, all[0]} {
					if view.Name != "copy" || view.Incarnation != id || view.GoalConfigRevision != baseline+uint64(change) ||
						view.RestoreRevision == nil || *view.RestoreRevision != baseline {
						t.Errorf("marked view = %+v, baseline=%d", view, baseline)
					}
				}
			}
			if previous == "" {
				// Stop the first restore's reader after its SQL read and before
				// the API attaches any marker to the result.
				pause.Store(true)
				go func() {
					rows, err := client.Agents(ctx)
					if err != nil {
						t.Error(err)
					}
					delayed <- rows
				}()
				awaitRecovery(t, captured)
				(&poolRemoval{privateFixture: h}).probeWriters()
			}
			previous = id
		})
		if _, err := backup.Build(&archive, h.core, dir, "source", backup.Options{Modules: probe}, nil); err != nil {
			t.Fatal(err)
		}
		opts := backup.RestoreOptions{NewName: "copy", Force: previous != "", Context: ctx, References: h.refs, Modules: probe}
		opts.BeginRestore = func(context.Context, string) (backup.RestoreGuard, error) {
			unblock()
			rows := awaitRecovery(t, delayed)
			if !h.refs.Removing("copy") || len(rows) != 2 || rows[0].Incarnation != previous || rows[0].RestoreRevision != nil {
				t.Fatalf("previous incarnation saw the next reservation: %+v", rows)
			}
			return backup.RestoreGuard{}, nil
		}
		if _, err := backup.Restore(&archive, h.core, dir, opts); err != nil {
			t.Fatal(err)
		}
		if previous != h.identity("copy") || h.refs.Removing("copy") {
			t.Fatal("missing import or marker leak")
		}
	}

	// Keep and removal take the same name reservation but must never
	// advertise a restore, even while the old row is still readable.
	for _, keep := range []bool{true, false} {
		finish, err := h.refs.BeginRemoval(ctx, "copy")
		if err != nil {
			t.Fatal(err)
		}
		view, err := client.Agent(ctx, "copy")
		if err != nil || view.Incarnation != previous || view.RestoreRevision != nil {
			t.Fatalf("removing copy: %+v, %v", view, err)
		}
		if keep {
			a, err := as.Get("copy")
			if err != nil {
				t.Fatal(err)
			}
			if err := as.DisableKept(a); err != nil {
				t.Fatal(err)
			}
		} else if err := as.Remove("copy"); err != nil {
			t.Fatal(err)
		}
		finish()
	}
}
