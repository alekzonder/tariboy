package groups

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	p "github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

var alice = p.Member{Name: "alice", Incarnation: strings.Repeat("a", 32)}
var bob = p.Member{Name: "bob", Incarnation: strings.Repeat("b", 32)}

type registry struct {
	modkit.Core
	members []p.Member
	err     error
}

func (r *registry) Agents(context.Context) ([]api.AgentView, error) {
	out := []api.AgentView{}
	for _, v := range r.members {
		out = append(out, api.AgentView{Name: v.Name, Incarnation: v.Incarnation})
	}
	return out, r.err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func serve(t *testing.T, dir string, r *registry) (*Module, p.Services) {
	t.Helper()
	m := New("1.2.3")
	must(t, m.open(t.Context(), modkit.Env{Workdir: dir, Core: r}))
	t.Cleanup(func() { m.active.Load().root.Close() })
	return m, p.Services{Call: func(ctx context.Context, module, name string, in, out any) error {
		if module != "groups" {
			t.Fatal(module)
		}
		for _, s := range m.Services {
			if s.Name == name {
				raw, err := json.Marshal(in)
				must(t, err)
				result, err := s.Handler(ctx, raw)
				if err != nil {
					return err
				}
				data, err := json.Marshal(result)
				must(t, err)
				return json.Unmarshal(data, out)
			}
		}
		t.Fatalf("unknown service %q", name)
		return nil
	}}
}

func TestMembership(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	r := &registry{}
	_, s := serve(t, dir, r)
	if _, err := s.Assign(ctx, "invalid", p.Member{Name: "../evil", Incarnation: alice.Incarnation}); err == nil {
		t.Fatal("invalid agent accepted")
	}
	v, err := s.Create(ctx, "z", alice.Name)
	must(t, err)
	if len(v.Groups) != 1 || v.Groups[0].Lead != "alice" || len(v.Groups[0].Members) != 0 {
		t.Fatal(v)
	}
	r.members = []p.Member{bob, alice}
	if _, err = s.SetLead(ctx, "z", alice); err == nil {
		t.Fatal("nonmember lead")
	}
	_, err = s.Assign(ctx, "z", bob)
	must(t, err)
	v, err = s.Assign(ctx, "z", alice)
	must(t, err)
	if v.Groups[0].Members[0] != alice || v.Groups[0].Lead != "alice" {
		t.Fatal(v)
	}
	_, err = s.SetLead(ctx, "z", bob)
	must(t, err)
	v, err = s.Assign(ctx, "a", bob)
	must(t, err)
	if v.Groups[0].Name != "a" || v.Groups[1].Lead != "" {
		t.Fatal(v)
	}
	if _, err = s.Leave(ctx, "z", bob); err == nil {
		t.Fatal("wrong group")
	}
	v, err = s.Leave(ctx, "a", bob)
	must(t, err)
	if len(v.Groups[0].Members) != 0 {
		t.Fatal(v)
	}
	_, err = s.SetLead(ctx, "z", alice)
	must(t, err)
	r.err = errors.New("offline")
	if _, err = s.Snapshot(ctx); err == nil {
		t.Fatal("reader failed")
	}
	r.err = nil
	_, s = serve(t, dir, r)
	v, err = s.Snapshot(ctx)
	must(t, err)
	if v.Groups[1].Members[0] != alice {
		t.Fatal(v)
	}
	r.members[1].Incarnation = strings.Repeat("c", 32)
	_, s = serve(t, dir, r)
	v, err = s.Snapshot(ctx)
	must(t, err)
	if len(v.Groups[1].Members) != 0 || v.Groups[1].Lead != "" {
		t.Fatal(v)
	}
	if _, err = s.Assign(ctx, "z", alice); err == nil {
		t.Fatal("stale assignment")
	}
}

func TestVolumes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	_, s := serve(t, dir, &registry{members: []p.Member{alice}})
	if _, err := s.Create(ctx, "../x", ""); err == nil {
		t.Fatal("unsafe name")
	}
	v, err := s.Assign(ctx, "x", alice)
	must(t, err)
	shared := v.Groups[0].SharedDir
	must(t, os.WriteFile(filepath.Join(shared, "data"), []byte("ok"), 0600))
	root := filepath.Join(dir, "volumes")
	must(t, os.Mkdir(filepath.Join(root, "blocked"), 0700))
	if _, err = s.Rename(ctx, "x", "blocked"); err == nil {
		t.Fatal("overwritten directory")
	}
	must(t, os.Symlink(t.TempDir(), filepath.Join(root, "link")))
	if _, err = s.Create(ctx, "link", ""); err == nil {
		t.Fatal("followed symlink")
	}
	file := filepath.Join(dir, "groups.json")
	must(t, os.Rename(file, file+".saved"))
	must(t, os.Mkdir(file, 0700))
	if _, err = s.Rename(ctx, "x", "y"); err == nil {
		t.Fatal("write succeeded")
	}
	must(t, os.Remove(file))
	must(t, os.Rename(file+".saved", file))
	_, err = os.Stat(filepath.Join(shared, "data"))
	must(t, err)
	v, err = s.Rename(ctx, "x", "y")
	must(t, err)
	if v.Groups[0].Members[0] != alice || v.Groups[0].Name != "y" {
		t.Fatal(v)
	}
	path := filepath.Join(v.Groups[0].SharedDir, "data")
	_, err = s.Remove(ctx, "y", false)
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != "ok" {
		t.Fatal(string(data))
	}
	_, err = s.Create(ctx, "y", "")
	must(t, err)
	_, err = s.Remove(ctx, "y", true)
	must(t, err)
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	must(t, os.WriteFile(file, []byte("{}"), 0600))
	if err = New("1.2.3").open(ctx, modkit.Env{Workdir: dir, Core: &registry{}}); err == nil {
		t.Fatal("accepted corrupt metadata")
	}
}

func hook(t *testing.T, m *Module, name string, in any) any {
	t.Helper()
	data, err := json.Marshal(in)
	must(t, err)
	result, err := m.Hooks[name](t.Context(), data)
	must(t, err)
	return result
}

func TestArchive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, s := serve(t, t.TempDir(), &registry{members: []p.Member{alice, bob}})
	_, err := s.Assign(ctx, "team", alice)
	must(t, err)
	_, err = s.SetLead(ctx, "team", alice)
	must(t, err)
	data := hook(t, m, api.HookAgentExport, api.ExportRequest{Agent: alice.Name}).(api.ExportResponse).Data
	if string(data) != `{"group":"team"}` {
		t.Fatal(string(data))
	}
	hook(t, m, api.HookAgentImport, api.ImportRequest{Data: data, Agent: bob.Name, Incarnation: bob.Incarnation})
	dir := t.TempDir()
	hook(t, m, api.HookDataSnapshot, api.SnapshotRequest{Dir: dir})
	_, s = serve(t, dir, &registry{members: []p.Member{bob}})
	v, err := s.Snapshot(ctx)
	must(t, err)
	if len(v.Groups[0].Members) != 1 || v.Groups[0].Members[0] != bob || v.Groups[0].Lead != "" {
		t.Fatal(v)
	}
}

func TestRejectMalformedRegistryAndSnapshotLink(t *testing.T) {
	t.Parallel()
	r := &registry{members: []p.Member{alice}}
	m, s := serve(t, t.TempDir(), r)
	_, err := s.Assign(t.Context(), "x", alice)
	must(t, err)
	r.members = append(r.members, p.Member{Name: bob.Name, Incarnation: alice.Incarnation})
	if _, err := s.Snapshot(t.Context()); err == nil {
		t.Error("accepted duplicate incarnation")
	}
	r.members = r.members[:1]
	link := filepath.Join(t.TempDir(), "target")
	must(t, os.Symlink(t.TempDir(), link))
	data, err := json.Marshal(api.SnapshotRequest{Dir: link})
	must(t, err)
	if _, err := m.Hooks[api.HookDataSnapshot](t.Context(), data); err == nil {
		t.Error("snapshot followed a symlink")
	}
}

func TestWorkdirReplacement(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "work")
	_, s := serve(t, dir, &registry{})
	ctx := t.Context()
	v, err := s.Create(ctx, "x", "")
	must(t, err)
	for path, want := range map[string]os.FileMode{
		dir:                                0700,
		filepath.Join(dir, "groups.json"):  0600,
		filepath.Join(dir, "volumes"):      0700,
		filepath.Join(dir, "volumes", "x"): 0700,
		v.Groups[0].SharedDir:              0700,
	} {
		info, err := os.Stat(path)
		must(t, err)
		if info.Mode().Perm() != want {
			t.Errorf("%s permissions %o", path, info.Mode().Perm())
		}
	}
	other := t.TempDir()
	data := filepath.Join(other, "volumes", "x", "shared", "data")
	must(t, os.MkdirAll(filepath.Dir(data), 0700))
	must(t, os.WriteFile(data, []byte("keep"), 0600))
	must(t, os.Rename(dir, dir+".old"))
	must(t, os.Symlink(other, dir))
	if _, err = s.Snapshot(ctx); err == nil {
		t.Error("shared a replaced directory")
	}
	if _, err = s.Remove(ctx, "x", true); err == nil {
		t.Error("accepted removal after replacement")
	}
	if _, err = os.Stat(filepath.Join(other, "groups.json")); !os.IsNotExist(err) {
		t.Error("wrote outside workdir")
	}
	_, err = os.Stat(data)
	must(t, err)
}

func TestInterruptedRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, s := serve(t, dir, &registry{})
	ctx := t.Context()
	v, err := s.Create(ctx, "x", "")
	must(t, err)
	file := filepath.Join(v.Groups[0].SharedDir, "data")
	must(t, os.WriteFile(file, []byte("keep"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "rename.json"), []byte(`{"name":"x","new_name":"y"}`), 0600))
	must(t, os.Rename(filepath.Join(dir, "volumes", "x"), filepath.Join(dir, "volumes", "y")))
	_, s = serve(t, dir, &registry{})
	_, err = s.Create(ctx, "y", "")
	must(t, err)
	if _, err = os.Stat(filepath.Join(dir, "volumes", "y", "shared", "data")); !os.IsNotExist(err) {
		t.Error("new group inherited moved files")
	}
	_, err = os.Stat(file)
	must(t, err)
}

func TestRetryVolumeCleanup(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	work := t.TempDir()
	_, s := serve(t, work, &registry{})
	ctx := t.Context()
	v, err := s.Create(ctx, "x", "")
	must(t, err)
	dir := v.Groups[0].SharedDir
	must(t, os.WriteFile(filepath.Join(dir, "data"), []byte("delete"), 0600))
	must(t, os.Chmod(dir, 0500))
	_, err = s.Remove(ctx, "x", true)
	pending := filepath.Join(work, ".removing", "x", "shared")
	must(t, os.Chmod(pending, 0700))
	_, s = serve(t, work, &registry{})
	if _, err := s.Create(ctx, "x", ""); err == nil {
		t.Fatal("reused a pending volume")
	}
	var failure modkit.Error
	if !errors.As(err, &failure) || failure.Code != "volume_cleanup_failed" || !strings.Contains(failure.Msg, "retry") {
		t.Errorf("want retry guidance, got %v", err)
	}
	_, err = s.Remove(ctx, "x", true)
	must(t, err)
	if _, err = os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestRemovePublicationFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, s := serve(t, dir, &registry{members: []p.Member{alice}})
	ctx := t.Context()
	v, err := s.Assign(ctx, "x", alice)
	must(t, err)
	file := filepath.Join(v.Groups[0].SharedDir, "data")
	must(t, os.WriteFile(file, []byte("keep"), 0600))
	metadata := filepath.Join(dir, "groups.json")
	must(t, os.Rename(metadata, metadata+".saved"))
	must(t, os.Mkdir(metadata, 0700))
	if _, err = s.Remove(ctx, "x", true); err == nil {
		t.Fatal("published despite blocked metadata")
	}
	must(t, os.Remove(metadata))
	must(t, os.Rename(metadata+".saved", metadata))
	v, err = s.Snapshot(ctx)
	must(t, err)
	if v.Groups[0].Members[0] != alice {
		t.Fatal(v)
	}
	data, err := os.ReadFile(file)
	must(t, err)
	if string(data) != "keep" {
		t.Fatal(string(data))
	}
}

func TestInterruptedRemove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, s := serve(t, dir, &registry{})
	v, err := s.Create(t.Context(), "x", "")
	must(t, err)
	file := filepath.Join(v.Groups[0].SharedDir, "data")
	must(t, os.WriteFile(file, []byte("keep"), 0600))
	must(t, os.Rename(filepath.Join(dir, "volumes", "x"), filepath.Join(dir, ".removing", "x")))
	serve(t, dir, &registry{})
	_, err = os.Stat(file)
	must(t, err)
}
