// Package library indexes the local resources of one runtime.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

type ResourceRef struct {
	SourceID string `json:"source_id"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
}

type LibraryQuery struct {
	SourceID string `json:"source_id,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Query    string `json:"query,omitempty"`
	CWD      string `json:"cwd,omitempty"`
	Harness  string `json:"harness,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

type LibraryEntry struct {
	Ref         ResourceRef `json:"ref"`
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Status      string      `json:"status"`
	Writable    bool        `json:"writable"`
	Command     string      `json:"command,omitempty"`
}

type LibrarySource struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Writable bool   `json:"writable"`
	Branch   string `json:"branch,omitempty"`
	Revision string `json:"revision,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	Harness  string `json:"harness,omitempty"`
}

type LibraryIssue struct {
	SourceID string `json:"source_id"`
	Message  string `json:"message"`
}

type LibraryPage struct {
	AllowExternalDirectories bool            `json:"allow_external_directories,omitempty"`
	Entries                  []LibraryEntry  `json:"entries"`
	Sources                  []LibrarySource `json:"sources"`
	Next                     string          `json:"next,omitempty"`
	Issues                   []LibraryIssue  `json:"issues"`
}

type Catalog struct {
	AllowExternalDirectories bool
	Registry                 stores.Registry
	PromptEntry              func(id, root, name string) (LibraryEntry, error)
	LocalImages              func(context.Context) ([]imgstore.Entry, error)
	Inventory                func(context.Context, InventoryQuery) (Inventory, error)
	base                     paths.Home
	env                      []string
	// Resolve an earlier selection independently of the destination thread's cwd.
	dirs sync.Map
}

func New(base string, env []string) *Catalog {
	home := paths.Home(base)
	return &Catalog{Registry: stores.Registry{Home: home}, base: home, env: env}
}

type source struct {
	LibrarySource
	store        stores.Store
	native       []string
	servers      []LibraryEntry
	synced       map[string]bool
	includeCodex bool
}

func (c *Catalog) myStore() stores.Store {
	return stores.Store{ID: "my", Kind: stores.KindDir, Name: "My Library", Source: filepath.Join(string(c.base), "library"), Writable: true}
}

type SkillDirs struct {
	Home    map[string][]string `json:"home"`
	Project []string            `json:"project"`
}

func (c *Catalog) sources(ctx context.Context, q LibraryQuery) ([]source, error) {
	my := c.myStore()
	all := []source{{LibrarySource: LibrarySource{ID: my.ID, Name: my.Name, Kind: "local", Writable: true}, store: my}}
	native, err := c.nativeSources(ctx, q)
	list, regErr := c.registeredSources(append(all, native...))
	return list, errors.Join(err, regErr)
}
func (c *Catalog) nativeSources(ctx context.Context, q LibraryQuery) ([]source, error) {
	var all []source
	query := InventoryQuery{Harness: q.Harness, CWD: q.CWD}
	var data Inventory
	var err error
	if c.Inventory != nil {
		data, err = c.Inventory(ctx, query)
	} else {
		data, err = Discover(c.env, query)
	}
	if err != nil {
		return nil, err
	}
	home, project := data.Home, data.Project
	for _, name := range slices.Sorted(maps.Keys(home)) {
		for _, dir := range home[name] {
			id := fmt.Sprintf("home:%s:%x", name, sha256.Sum256([]byte(dir)))
			root := filepath.Dir(dir)
			label := filepath.Base(root)
			if name == "opencode" && label == ".claude" {
				if sync, ok := claudeSync(dir); ok {
					all = append(all, sync)
				}
			}
			if strings.Contains(filepath.ToSlash(root), "/plugins/cache/") {
				label = filepath.Base(filepath.Dir(root)) + " · " + label
			}
			label = "HOME · " + name + " · " + label
			switch {
			case name == "codex" && filepath.Base(dir) == ".system":
				label, root = "Codex System", dir
			case name == "opencode" && filepath.Base(root) == "skills" && filepath.Base(dir) != "skills":
				label, root = "OpenCode Remote Skills", dir
			}
			all = append(all, source{
				LibrarySource: LibrarySource{ID: id, Kind: "home", Name: label, Harness: name},
				store:         stores.Store{Kind: stores.KindDir, Source: root},
				native:        []string{dir},
			})
		}
	}
	if q.CWD != "" {
		cwd := filepath.Clean(q.CWD)
		id := fmt.Sprintf("cwd:%x", sha256.Sum256([]byte(cwd)))
		s := source{LibrarySource: LibrarySource{ID: id, Kind: "cwd", Name: "Working directory"}, store: stores.Store{Kind: stores.KindDir, Source: cwd}, native: []string{}}
		s.includeCodex = q.Harness == "codex" || q.Harness == "" && home["codex"] != nil
		for _, dir := range project {
			s.native = append(s.native, filepath.Join(cwd, dir, "skills"))
		}
		all = append(all, s)
	}
	return append(all, serverSources(data.Servers, q.CWD)...), nil
}
func (c *Catalog) registeredSources(all []source) ([]source, error) {
	list, err := c.Registry.List()
	for _, s := range list {
		if !stores.ValidName(s.Name) || harnesskit.SensitiveText(s.Name) || harnesskit.SensitiveText(s.Ref) {
			err = errors.New("invalid source")
			continue
		}
		all = append(all, source{LibrarySource: registered(s), store: s})
	}
	return append(all, source{LibrarySource: LibrarySource{ID: "images", Name: "Local images", Kind: "images"}}), err
}

func (c *Catalog) inventory(s source) (stores.Inventory, error) {
	root := c.Registry.Root(s.store)
	real, err := filepath.EvalSymlinks(root)
	if (s.ID == "my" || s.Kind == "home") && errors.Is(err, os.ErrNotExist) {
		return stores.Inventory{}, nil
	}
	if err != nil || real != root || !filepath.IsAbs(real) {
		return stores.Inventory{}, errors.New("source unavailable")
	}
	if s.native == nil {
		inv, err := c.Registry.Inventory(s.store)
		if err != nil {
			return stores.Inventory{}, errors.New("source inventory unavailable")
		}
		return inv, nil
	}
	var inv stores.Inventory
	var problem error
	for _, dir := range s.native {
		canonical, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || canonical != dir {
			problem = errors.New("native skills directory unavailable")
			continue
		}
		codex := s.Harness == "codex" || s.Kind == "cwd" && filepath.Base(filepath.Dir(dir)) == ".agents" && s.includeCodex
		rows := stores.SkillScan{InsideSkills: codex, Manifest: s.synced}.Rows(dir)
		inv.Skills = append(inv.Skills, rows...)
	}
	return inv, problem
}

// Tree holds the bytes used to compute the revision. Callers must use these
// bytes for copies and launches instead of reading the source a second time.
type Tree struct {
	StoreRoot string
	Layers    []string
	Entry     LibraryEntry
	Dir       string
	Files     []skill.File
	MCP       tfile.MCPEntry
	manifest  *tfile.File
}

func PublicDescription(text string) string {
	if privateFile([]byte(text)) {
		return "[redacted]"
	}
	return text
}

func readTree(ctx context.Context, s source, root, kind, dir string) (Tree, error) {
	path, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(path) || harnesskit.SensitiveText(path) {
		return Tree{}, errors.New("invalid resource path")
	}
	files, _, err := skill.ReadTree(dir, func(name string) error {
		if name == ".git" && path == "." && s.store.Kind == stores.KindGit {
			return filepath.SkipDir
		}
		if filepath.Base(name) == ".git" {
			return errors.New("private Git metadata")
		}
		return ctx.Err()
	})
	if err != nil {
		return Tree{}, err
	}
	hash, err := skill.TreeHash(files)
	if err != nil {
		return Tree{}, err
	}
	ref := ResourceRef{SourceID: s.ID, Kind: kind, Path: filepath.ToSlash(path), Revision: hash}
	tree := Tree{StoreRoot: root, Dir: dir, Files: files, Entry: LibraryEntry{Ref: ref, Name: filepath.Base(dir), Status: "ready", Writable: s.Writable}}
	if kind == "skill" {
		name, desc, err := skill.ReadMeta(tree.body("SKILL.md"))
		if err != nil || harnesskit.SensitiveText(name) || path != "." && name != tree.Entry.Name {
			return Tree{}, errors.New("invalid skill")
		}
		tree.Entry.Name, tree.Entry.Description = name, PublicDescription(desc)
		return tree, nil
	}
	manifest, err := tfile.ParseBytes(filepath.Join(dir, tfile.Filename), tree.body(tfile.Filename))
	if err != nil {
		return Tree{}, err
	}
	tree.manifest = manifest
	if kind == "image-source" {
		tree.Entry.Status = "source"
		return tree, nil
	}
	return tree.withMCP()
}

// Broken drafts remain editable. Only a complete local dependency chain can build.
func (tree *Tree) bindImage(ctx context.Context, root string) {
	ref := &tree.Entry.Ref
	if ref.Kind != "image-source" {
		return
	}
	layers, err := build.StoreInputs(ctx, root, filepath.Join(root, ref.Path))
	if err == nil {
		tree.Layers = layers
		ref.Revision += fmt.Sprintf(":%x", sha256.Sum256([]byte(strings.Join(layers, ""))))
	}
}

func (tree Tree) withMCP() (Tree, error) {
	manifest := tree.manifest
	if len(manifest.MCP) != 1 || manifest.MCP[0].Name != tree.Entry.Name {
		return Tree{}, errors.New("expected a single matching MCP server")
	}
	tree.MCP = manifest.MCP[0]
	tree.Entry.Command = filepath.Join(tree.MCP.Dir, tree.MCP.Command)
	invocation := tree.Entry.Command + " " + strings.Join(tree.MCP.Args, " ")
	if len(invocation) > 16<<10 || privateFile([]byte(invocation)) || strings.IndexFunc(invocation, func(r rune) bool { return !unicode.IsPrint(r) }) != -1 {
		return Tree{}, errors.New("private MCP command")
	}
	for _, arg := range tree.MCP.Args {
		if privateFile([]byte(arg)) {
			return Tree{}, errors.New("private MCP argument")
		}
	}
	for _, file := range tree.Files {
		if file.RelativePath == tree.Entry.Command && file.Executable {
			return tree, nil
		}
	}
	return Tree{}, errors.New("missing MCP executable")
}

func (t Tree) body(path string) []byte {
	for _, file := range t.Files {
		if file.RelativePath == path {
			return file.Body
		}
	}
	return nil
}

// visit restricts resolution to inventory entries, never a caller-provided path.
func (c *Catalog) visit(ctx context.Context, s source, q LibraryQuery, path string, fn func(Tree) bool) error {
	inv, problem := c.inventory(s)
	if path == "" && c.PromptEntry != nil && (q.Kind == "" || q.Kind == "prompt") {
		for _, row := range inv.Prompts {
			if err := ctx.Err(); err != nil {
				return err
			}
			entry, err := c.PromptEntry(s.ID, c.Registry.Root(s.store), row.Name)
			if err != nil {
				problem = errors.New("invalid or inaccessible prompt skipped")
				continue
			}
			if !fn(Tree{Entry: entry}) {
				return problem
			}
		}
	}
	root := c.Registry.Root(s.store)
	row := func(kind, dir string) bool {
		if q.Kind != "" && q.Kind != kind {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if dir == "" {
			problem = errors.New("source inventory unavailable or truncated")
			return true
		}
		if path != "" {
			rel, err := filepath.Rel(root, dir)
			if err != nil || filepath.ToSlash(rel) != path {
				return true
			}
		}
		t, err := readTree(ctx, s, root, kind, dir)
		if err != nil {
			problem = errors.New("unsafe or invalid resource skipped")
			return true
		}
		t.bindImage(ctx, root)
		return fn(t)
	}
	for _, v := range inv.Skills {
		if !row("skill", v.Dir) {
			return problem
		}
	}
	for _, v := range inv.MCP {
		if !row("mcp", v.Dir) {
			return problem
		}
	}
	for _, v := range inv.Images {
		if !row("image-source", v.Dir) {
			break
		}
	}
	return problem
}

func (c *Catalog) Resolve(ctx context.Context, ref ResourceRef, q LibraryQuery) (Tree, error) {
	if q.CWD != "" && !filepath.IsAbs(q.CWD) {
		return Tree{}, errors.New("absolute working directory required")
	}
	q.Kind = ref.Kind
	q.Harness = ""
	if cwd, ok := c.dirs.Load(ref.SourceID); ok {
		q.CWD = cwd.(string)
	}
	all, _ := c.sources(ctx, q)
	for _, s := range all {
		if s.ID != ref.SourceID || s.Kind == "native" || s.Kind == "images" || s.store.Kind == stores.KindRegistry {
			continue
		}
		var found Tree
		c.visit(ctx, s, q, ref.Path, func(t Tree) bool {
			if t.Entry.Ref != ref {
				return true
			}
			found = t
			return false
		})
		if found.Dir != "" {
			return found, nil
		}
	}
	if ctx.Err() != nil {
		return Tree{}, ctx.Err()
	}
	return Tree{}, errors.New("resource unavailable or revision changed")
}

func (c *Catalog) images(ctx context.Context, s source, add func(LibraryEntry) bool) error {
	if s.store.Kind == stores.KindRegistry {
		path := s.store.Source
		if !imgstore.ValidRegistryRef(path) || harnesskit.SensitiveText(path) {
			return errors.New("invalid registry reference")
		}
		revision := path
		if _, digest, ok := strings.Cut(path, "@sha256:"); ok {
			revision = digest
		}
		add(LibraryEntry{Ref: ResourceRef{SourceID: s.ID, Kind: "image", Path: path, Revision: revision}, Name: filepath.Base(path), Status: "remote"})
		return nil
	}
	if c.LocalImages == nil {
		return nil
	}
	entries, err := c.LocalImages(ctx)
	if err != nil {
		return errors.New("local images unavailable")
	}
	var issue error
	for _, v := range entries {
		path := v.Name + ":" + v.Tag
		if harnesskit.SensitiveText(path) {
			issue = errors.New("invalid local image reference skipped")
			continue
		}
		if !add(LibraryEntry{Ref: ResourceRef{SourceID: s.ID, Kind: "image", Path: path, Revision: v.Digest}, Name: path, Status: "ready"}) {
			break
		}
	}
	return issue
}

func (c *Catalog) List(ctx context.Context, q LibraryQuery) (LibraryPage, error) {
	page := LibraryPage{AllowExternalDirectories: c.AllowExternalDirectories, Entries: []LibraryEntry{}, Sources: []LibrarySource{}, Issues: []LibraryIssue{}}
	if q.CWD != "" && !filepath.IsAbs(q.CWD) {
		return page, errors.New("absolute working directory required")
	}
	offset := 0
	if q.Cursor != "" {
		n, err := strconv.Atoi(q.Cursor)
		if err != nil || n < 0 {
			return page, errors.New("invalid library cursor")
		}
		offset = n
	}
	all, err := c.sources(ctx, q)
	if err != nil {
		page.Issues = append(page.Issues, LibraryIssue{SourceID: "registry", Message: "Source registry unavailable"})
	}
	query := strings.ToLower(strings.TrimSpace(q.Query))
	size, skip := 0, offset
	for _, s := range all {
		if err := ctx.Err(); err != nil {
			return LibraryPage{}, err
		}
		page.Sources = append(page.Sources, s.LibrarySource)
		if q.SourceID != "" && s.ID != q.SourceID || page.Next != "" {
			continue
		}
		add := func(e LibraryEntry) bool {
			if !strings.Contains(strings.ToLower(e.Name+" "+e.Description+" "+s.Name+" "+e.Ref.Path), query) {
				return true
			}
			if skip > 0 {
				skip--
				return true
			}
			data, _ := json.Marshal(e)
			if len(page.Entries) >= 100 || size+len(data) > 512<<10 {
				page.Next = strconv.Itoa(offset + len(page.Entries))
				return false
			}
			size += len(data)
			if s.Kind == "cwd" {
				c.dirs.Store(s.ID, s.store.Source)
			}
			page.Entries = append(page.Entries, e)
			return true
		}
		issue := c.listSource(ctx, s, q, add)
		if issue != nil {
			page.Issues = append(page.Issues, LibraryIssue{SourceID: s.ID, Message: issue.Error()})
		}
	}
	if err := ctx.Err(); err != nil {
		return LibraryPage{}, err
	}
	if data, _ := json.Marshal(page); len(data) > 900<<10 {
		return LibraryPage{}, errors.New("library source list exceeds response limit")
	}
	return page, nil
}

func (c *Catalog) listSource(ctx context.Context, s source, q LibraryQuery, add func(LibraryEntry) bool) error {
	switch {
	case s.Kind == "native":
		if q.Kind == "" || q.Kind == "mcp" {
			for _, entry := range s.servers {
				if !add(entry) {
					break
				}
			}
		}
	case s.Kind == "images" || s.store.Kind == stores.KindRegistry:
		if q.Kind == "" || q.Kind == "image" {
			return c.images(ctx, s, add)
		}
	default:
		return c.visit(ctx, s, q, "", func(t Tree) bool { return add(t.Entry) })
	}
	return nil
}
