package commands

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
)

// capabilitiesAgentCtx returns a context with agent a1 on the built schema-v2
// image worker:latest, whose capabilities are loop, mail and tasks.
func capabilitiesAgentCtx(t *testing.T) (*dispatch.Ctx, *agent.Store) {
	t.Helper()
	c, as, _ := ctxWithStore(t)
	source := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir()}
	for name, launcher := range map[string]string{"loop": "scripts/loop.sh", "mail": "", "tasks": "scripts/tasks.sh"} {
		dir := filepath.Join(source.Dir, "skills", name)
		write := func(rel, body string, mode os.FileMode) {
			t.Helper()
			path := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
		write("SKILL.md", "---\nname: "+name+"\ndescription: Test "+name+".\n---\n", 0o600)
		if launcher != "" {
			write(launcher, "#!/bin/sh\n", 0o700)
		}
		source.Capabilities = append(source.Capabilities, imagefile.V2Capability{Name: name})
		source.Skills = append(source.Skills, imagefile.SkillEntry{Dir: "./skills/" + name})
	}
	sort.Slice(source.Capabilities, func(i, j int) bool { return source.Capabilities[i].Name < source.Capabilities[j].Name })
	ref := image.Ref{Name: "worker", Tag: "latest"}
	manifest, err := image.BuildV2(source, imagefile.ResolveRoots{}, ref, imageStore(c), time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "a1", ImageRef: ref.String(), ImageDigest: manifest.Digest, Capabilities: []string{"loop", "mail", "tasks"}, OnTimeout: "restart", OnError: "restart"}); err != nil {
		t.Fatal(err)
	}
	return c, as
}

func TestAgentCapabilitiesReadsAndReplacesList(t *testing.T) {
	t.Parallel()
	c, as := capabilitiesAgentCtx(t)
	read, err := h(t, "agent.capabilities")(c, registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := (AgentCapabilitiesResult{Name: "a1", Capabilities: []string{"loop", "mail", "tasks"}}); !reflect.DeepEqual(read, want) {
		t.Fatalf("read = %#v, want %#v", read, want)
	}
	for _, value := range []any{"loop,mail", []any{"loop", "mail"}} {
		set, err := h(t, "agent.capabilities")(c, registry.Params{"name": "a1", "value": value})
		if err != nil {
			t.Fatal(err)
		}
		if want := (AgentCapabilitiesResult{Name: "a1", Capabilities: []string{"loop", "mail"}}); !reflect.DeepEqual(set, want) {
			t.Fatalf("set %#v = %#v, want %#v", value, set, want)
		}
		if a, err := as.Get("a1"); err != nil || !reflect.DeepEqual(a.Capabilities, []string{"loop", "mail"}) {
			t.Fatalf("stored capabilities = %v, %v", a.Capabilities, err)
		}
	}
	empty, err := h(t, "agent.capabilities")(c, registry.Params{"name": "a1", "value": ""})
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.(AgentCapabilitiesResult).Capabilities; got == nil || len(got) != 0 {
		t.Fatalf("empty list = %#v, want [] not null", got)
	}
}

func TestAgentCapabilitiesRejectsUnknownAndForeignCapabilities(t *testing.T) {
	t.Parallel()
	c, as := capabilitiesAgentCtx(t)
	for _, test := range []struct{ value, code string }{
		{"loop,nope", "bad_capabilities"},
		{"loop,loop", "bad_capabilities"},
		{"loop,schedule", "capability_not_in_image"},
	} {
		_, err := h(t, "agent.capabilities")(c, registry.Params{"name": "a1", "value": test.value})
		userErr, ok := err.(api.UserError)
		if !ok || userErr.Code != test.code || userErr.Status != http.StatusBadRequest {
			t.Fatalf("value %q = %#v, want %s", test.value, err, test.code)
		}
	}
	if a, err := as.Get("a1"); err != nil || !reflect.DeepEqual(a.Capabilities, []string{"loop", "mail", "tasks"}) {
		t.Fatalf("capabilities after rejected values = %v, %v", a.Capabilities, err)
	}
	if _, err := h(t, "agent.capabilities")(c, registry.Params{"name": "ghost"}); err == nil {
		t.Fatal("unknown agent accepted")
	}
}
