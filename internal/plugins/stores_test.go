package plugins

import (
	"maps"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/stores"
)

func TestSupervisedStoresOperatorDeadlines(t *testing.T) {
	t.Parallel()
	m, err := ManifestOf(stores.New("1.0.0", t.TempDir()).FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	if m.OperatorDeadlines != nil || len(m.API.Commands) != 7 || len(m.API.RawRoutes) != 3 {
		t.Fatal("unexpected Stores manifest")
	}
	want := map[string]modproto.OperatorDeadline{}
	for _, cmd := range m.API.Commands {
		want[cmd.HTTP.Method+" "+cmd.HTTP.Path] = modproto.DeadlineCaller
	}
	for _, rt := range m.API.RawRoutes {
		want[rt.Method+" "+rt.Path] = modproto.DeadlineCaller
	}
	p := supervisedModule{source: BundledModule{Manifest: m}}
	for range 2 {
		got := p.manifest().OperatorDeadlines
		if !maps.Equal(got, want) {
			t.Fatalf("deadlines = %v, want %v", got, want)
		}
		clear(got)
	}
}

func TestStoresAgentActivation(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"parent", "withdraw"} {
		t.Run(reason, func(t *testing.T) {
			h, rp, activate := storeSourceHost(t)
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			_, life, release, ok := h.AgentSocket("stores")
			if !ok || release == nil {
				t.Fatal("not admitted")
			}

			id := resolveLiveToken(t, h.cfg.Tokens, rp.token)
			drained := make(chan error, 1)
			if reason == "parent" {
				h.rootCancel()
			} else {
				go func() { drained <- activate(false) }()
			}
			select {
			case <-life.Done():
			case <-time.After(time.Second):
				release()
				t.Fatal("activation not canceled before drain")
			}
			if !h.HasActiveTools(id) {
				t.Fatal("lost guarded callback")
			}
			if _, _, extra, ok := h.AgentSocket("stores"); ok || extra != nil {
				t.Fatal("admitted on cancelled activation")
			}
			release()
			if h.HasActiveTools(id) {
				t.Fatal("rejected admission counted")
			}
			if reason == "parent" {
				if err := activate(false); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err := <-drained; err != nil {
				t.Fatal(err)
			}
			rp.token = storeSourceToken(t, h)
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			defer activate(false)
			if h.HasActiveTools(resolveLiveToken(t, h.cfg.Tokens, rp.token)) {
				t.Fatal("replacement inherited tool")
			}
			_, next, nextRelease, ok := h.AgentSocket("stores")
			if !ok || next == life || next.Err() != nil || h.HasActiveTools(id) {
				t.Fatal("stale activation")
			}
			nextRelease()
		})
	}
}
