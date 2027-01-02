package build

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/lock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skillslock"
	srcpkg "github.com/alekzonder/tariboy/next/libs/imagekit/source"
)

const v4Image = `schema_version: 4
%s
skills:
  - dir: ./.agents/skills/a
  - dir: ./.agents/skills/b
  - dir: ./.agents/skills/c
prompts:
  - file: ./.agents/skills/a/a.md
  - file: ./own.md
`

// v4Env is a Store checkout under $TARIBOY_BASE_DIR/stores/acme with image img,
// whose skills come from skills-lock.json: a from github (served by a local
// repository), b from a local path of the image lock (which wins over the
// Store root's b), c from a local path of the Store root lock.
type v4Env struct {
	home  paths.Home
	root  string
	img   string
	repo  string
	store imgstore.Store
	opts  Options
}

func newV4Env(t *testing.T, capabilities string) v4Env {
	t.Helper()
	repo := newRemote(t)
	write(t, filepath.Join(repo, "skills/a/SKILL.md"), skillBody("a", "remote a"))
	write(t, filepath.Join(repo, "skills/a/a.md"), "prompt of a\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "skill a")
	home := paths.Home(t.TempDir())
	root := filepath.Join(string(home), "modules", "sample", "data", "acme")
	img := filepath.Join(root, "images", "img")
	write(t, filepath.Join(img, "Tariboyfile.yaml"), fmt.Sprintf(v4Image, capabilities))
	write(t, filepath.Join(img, "own.md"), "own prompt\n")
	write(t, filepath.Join(root, "skills/b/SKILL.md"), skillBody("b", "image b"))
	write(t, filepath.Join(root, "store-skills/b/SKILL.md"), skillBody("b", "store b"))
	write(t, filepath.Join(root, "skills/c/SKILL.md"), skillBody("c", "store c"))
	bHash, err := skillslock.Hash(filepath.Join(root, "skills/b"))
	if err != nil {
		t.Fatal(err)
	}
	cHash, err := skillslock.Hash(filepath.Join(root, "skills/c"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(img, skillslock.Filename), fmt.Sprintf(`{
  "version": 1,
  "skills": {
    "a": {"source": "acme/skills", "sourceType": "github", "skillPath": "skills/a/SKILL.md", "computedHash": "stale"},
    "b": {"source": "../../skills/b", "sourceType": "local", "computedHash": %q}
  }
}
`, bHash))
	// unused is never restored: only skills the Tariboyfile reaches are.
	write(t, filepath.Join(root, skillslock.Filename), fmt.Sprintf(`{"version":1,"skills":{
  "b": {"source": "./store-skills/b", "sourceType": "local", "computedHash": "x"},
  "c": {"source": "./skills/c", "sourceType": "local", "computedHash": %q},
  "unused": {"source": "nobody/nothing", "sourceType": "github", "skillPath": "skills/unused/SKILL.md", "computedHash": "x"}
}}
`, cHash))
	age(t, root)
	store := imgstore.Store{Dir: home.ImagesDir()}
	o := opts(img, store)
	o.StoreRoot = root
	missing := filepath.Join(t.TempDir(), "missing")
	o.Resolver = &srcpkg.Resolver{
		Home: home,
		Git:  gitx.Git{AllowLocal: true, Timeout: 30 * time.Second},
		RewriteURL: func(u string) string {
			if u == "https://github.com/acme/skills.git" {
				return repo
			}
			return missing
		},
	}
	return v4Env{home: home, root: root, img: img, repo: repo, store: store, opts: o}
}

// treeState lists every path under dir with its mode and content hash.
func treeState(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d", p, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			line += " " + hex.EncodeToString(sum[:])
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestV4SkillsLockBuild(t *testing.T) {
	env := newV4Env(t, "")
	before := treeState(t, env.root)
	res, err := Build(env.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Built {
		t.Fatalf("not built %+v", res)
	}
	if !slices.Equal(res.Warnings, []string{"Skill content differs from skills-lock.json"}) {
		t.Fatalf("warnings %q", res.Warnings)
	}
	if after := treeState(t, env.root); !slices.Equal(before, after) {
		t.Fatalf("Store changed:\nbefore %q\nafter  %q", before, after)
	}
	img, err := env.store.Open(imgstore.Ref{Name: "img", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "remote a", "b": "image b", "c": "store c"} {
		meta, members, ok := img.Skill(name)
		if !ok || meta.Source != "./.agents/skills/"+name || meta.Category != "source" {
			t.Fatalf("skill %s: %+v %v", name, meta, ok)
		}
		var found bool
		for _, m := range members {
			found = found || strings.Contains(string(m.Body), want)
		}
		if !found {
			t.Fatalf("skill %s does not hold %q", name, want)
		}
	}
	var sources []string
	for _, e := range img.Template.Entries {
		sources = append(sources, e.Source)
	}
	if !slices.Equal(sources, []string{"./.agents/skills/a/a.md", "./own.md"}) {
		t.Fatalf("prompts %q", sources)
	}

	lk, err := lock.Read(lock.PathFor(env.img, env.home))
	if err != nil {
		t.Fatal(err)
	}
	key := lock.Key("git", "https://github.com/acme/skills.git", "skills/a", "")
	if e, ok := lk.Entries[key]; !ok || len(lk.Entries) != 1 || e.Commit != gitIn(t, env.repo, "rev-parse", "HEAD") {
		t.Fatalf("lock %+v", lk)
	}

	// Pinned: the second build needs no network.
	if err := os.RemoveAll(env.repo); err != nil {
		t.Fatal(err)
	}
	env.opts.Resolver.Git.Timeout = 5 * time.Second
	again, err := Build(env.opts)
	if err != nil || again.Built || again.Digest != res.Digest {
		t.Fatalf("second build %+v %v", again, err)
	}
	if after := treeState(t, env.root); !slices.Equal(before, after) {
		t.Fatal("Store changed by the second build")
	}
}

func TestV4SkillsLockUpdateFollowsDefaultBranch(t *testing.T) {
	env := newV4Env(t, "")
	first, err := Build(env.opts)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(env.repo, "skills/a/SKILL.md"), skillBody("a", "remote a two"))
	gitIn(t, env.repo, "commit", "-q", "-am", "a two")
	if res, err := Build(env.opts); err != nil || res.Built {
		t.Fatalf("without --update %+v %v", res, err)
	}
	env.opts.Update = true
	res, err := Build(env.opts)
	if err != nil || !res.Built || res.Digest == first.Digest || len(res.Updates) != 1 {
		t.Fatalf("with --update %+v %v", res, err)
	}
}

func TestV4SkillsLockCapabilitiesWarning(t *testing.T) {
	env := newV4Env(t, "capabilities:\n  - name: mail")
	res, err := Build(env.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Warnings, "image declares capabilities; skills that need the tariboy daemon will not work here") {
		t.Fatalf("warnings %q", res.Warnings)
	}
	if res, err = Build(env.opts); err != nil || res.Built || len(res.Warnings) != 2 {
		t.Fatalf("up-to-date build keeps the warnings: %+v %v", res, err)
	}
}

func TestV4SkillMissingEverywhereFailsNamingIt(t *testing.T) {
	env := newV4Env(t, "")
	body := strings.Replace(fmt.Sprintf(v4Image, ""), "./.agents/skills/c\n", "./.agents/skills/c\n  - dir: ./.agents/skills/d\n", 1)
	write(t, filepath.Join(env.img, "Tariboyfile.yaml"), body)
	if _, err := Build(env.opts); err == nil || !strings.Contains(privateCause(err), "./.agents/skills/d") {
		t.Fatalf("err %v", err)
	}
}

func TestV4ModulesPathFailsNamingEntry(t *testing.T) {
	dir := source(t, "schema_version: 4\nskills:\n  - dir: $MODULES/mail/skills/mail\n    only: tariboy\n")
	if _, err := Build(Options{Tariboy: true, SourceDir: dir, Store: imgstore.Store{Dir: t.TempDir()}}); err == nil || !strings.Contains(privateCause(err), "$MODULES/mail/skills/mail") {
		t.Fatalf("err %v", err)
	}
	dir = source(t, "schema_version: 4\nprompts:\n  - file: $MODULES/mail/p.md\n    only: tariboy\n")
	if _, err := Build(Options{Tariboy: true, SourceDir: dir, Store: imgstore.Store{Dir: t.TempDir()}}); err == nil || !strings.Contains(privateCause(err), "$MODULES/mail/p.md") {
		t.Fatalf("err %v", err)
	}
}

func TestV4LocalOnlyLockNeedsNoResolver(t *testing.T) {
	dir := source(t, "schema_version: 4\nskills:\n  - dir: ./.agents/skills/alpha\n")
	write(t, filepath.Join(dir, skillslock.Filename), `{"version":1,"skills":{"alpha":{"source":"./skills/alpha","sourceType":"local","computedHash":"x"}}}`)
	res, err := Build(opts(dir, imgstore.Store{Dir: t.TempDir()}))
	if err != nil || !res.Built {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, lock.Filename)); err == nil {
		t.Fatal("a local-only skills lock wrote tariboy-skills-lock.json")
	}
}

func TestV4InstalledSkillUsedAsIsForPathBuild(t *testing.T) {
	dir := source(t, "schema_version: 4\nskills:\n  - dir: ./.agents/skills/alpha\n")
	write(t, filepath.Join(dir, ".agents/skills/alpha/SKILL.md"), skillBody("alpha", "installed"))
	write(t, filepath.Join(dir, skillslock.Filename), `{"version":1,"skills":{"alpha":{"source":"./missing/alpha","sourceType":"local","computedHash":"x"}}}`)
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	img, err := store.Open(imgstore.Ref{Name: "demo", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	_, members, _ := img.Skill("alpha")
	if len(members) == 0 || !strings.Contains(string(members[0].Body), "installed") {
		t.Fatalf("members %+v", members)
	}
}

func TestV4StoreBuildRestoresOverInstalledSkill(t *testing.T) {
	env := newV4Env(t, "")
	write(t, filepath.Join(env.img, ".agents/skills/b/SKILL.md"), skillBody("b", "installed b"))
	if _, err := Build(env.opts); err != nil {
		t.Fatal(err)
	}
	img, err := env.store.Open(imgstore.Ref{Name: "img", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	_, members, _ := img.Skill("b")
	if len(members) == 0 || !strings.Contains(string(members[0].Body), "image b") {
		t.Fatalf("members %+v", members)
	}
}

func TestDaemonReusesSkillPinOffline(t *testing.T) {
	env := newV4Env(t, "")
	if _, err := Build(env.opts); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	stage := t.TempDir()
	if err := imagekit.NewSkills(string(env.home)).Restore(t.Context(), env.root, env.img, stage, io.Discard); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(stage, ".agents/skills/a/SKILL.md"))
	if err != nil || !strings.Contains(string(body), "remote a") {
		t.Fatalf("cached skill: %q, %v", body, err)
	}
}
