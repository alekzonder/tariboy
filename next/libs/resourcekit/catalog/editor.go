package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

type ResourceFile struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Base64     string `json:"base64,omitempty"`
	Executable bool   `json:"executable,omitempty"`
	Omitted    bool   `json:"omitted,omitempty"`
}

type ResourceDraft struct {
	SourceID         string         `json:"source_id"`
	Kind             string         `json:"kind"`
	Name             string         `json:"name"`
	Path             string         `json:"path,omitempty"`
	ExpectedRevision string         `json:"expected_revision,omitempty"`
	Files            []ResourceFile `json:"files"`
	Exclusions       []string       `json:"exclusions,omitempty"`
}

type CopyRequest struct {
	Ref      ResourceRef `json:"ref"`
	TargetID string      `json:"target_id"`
	Name     string      `json:"name,omitempty"`
}

type ResourceDetail struct {
	Args       []string       `json:"args,omitempty"`
	Entry      LibraryEntry   `json:"entry"`
	Files      []ResourceFile `json:"files"`
	Origin     *ResourceRef   `json:"origin,omitempty"`
	Changes    []FileChange   `json:"changes,omitempty"`
	Repository string         `json:"repository,omitempty"`
	Branch     string         `json:"branch,omitempty"`
	Head       string         `json:"head,omitempty"`
	Upstream   string         `json:"upstream,omitempty"`
}

var secretFlag = regexp.MustCompile(`(?i)--(?:password|passwd|secret|token|api[-_]?key|access[-_]?key|credentials?)(?:["',\s=]|$)`)

var privateURI = regexp.MustCompile(`(?i)\bfile:/|[a-z][a-z0-9+.-]*://[^/?#@\s]+@`)

func privateFile(body []byte) bool {
	return harnesskit.SensitiveText(string(body)) || secretFlag.Match(body) || privateURI.Match(body)
}

func safePath(p string) bool {
	return fs.ValidPath(p) && p != "." && !strings.ContainsAny(p, "\\\x00\n\r") && !strings.Contains("/"+strings.ToLower(p)+"/", "/.git/") && !harnesskit.SensitiveText(p)
}

// Provenance stays outside the copied tree and never becomes part of a commit.
func (c *Catalog) originPath(ref ResourceRef) string {
	return filepath.Join(string(c.base), fmt.Sprintf(".library-copy-%x", sha256.Sum256([]byte(ref.SourceID+"\x00"+ref.Path))))
}

func (c *Catalog) saveOrigin(ref, origin ResourceRef) error {
	data, _ := json.Marshal(origin)
	f, err := os.CreateTemp(string(c.base), ".origin-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.originPath(ref))
}

func (c *Catalog) Inspect(ctx context.Context, ref ResourceRef) (ResourceDetail, error) {
	t, err := c.Resolve(ctx, ref, LibraryQuery{})
	if err != nil {
		return ResourceDetail{}, err
	}
	info := ResourceDetail{Entry: t.Entry, Args: t.MCP.Args, Files: []ResourceFile{}}
	if data, err := fsafe.ReadFileNoFollow(c.originPath(ref), 16<<10); err == nil && !harnesskit.SensitiveText(string(data)) {
		_ = json.Unmarshal(data, &info.Origin)
	}
	budget := 384 << 10
	for _, f := range t.Files {
		if !safePath(f.RelativePath) {
			return ResourceDetail{}, errors.New("resource contains unsafe paths")
		}
		file := ResourceFile{Path: f.RelativePath, Executable: f.Executable}
		if len(f.Body) > budget || !utf8.Valid(f.Body) || bytes.IndexByte(f.Body, 0) >= 0 || privateFile(f.Body) {
			file.Omitted = true
		} else {
			file.Content = string(f.Body)
			budget -= len(f.Body)
		}
		info.Files = append(info.Files, file)
	}
	if t.Entry.Writable && ref.SourceID != "my" {
		_, s, err := c.registration(ref.SourceID)
		if err != nil {
			return ResourceDetail{}, err
		}
		if s.Kind == stores.KindGit {
			if err = c.inspectGit(ctx, *s, t, &info); err != nil {
				return ResourceDetail{}, err
			}
		}
	}
	if data, _ := json.Marshal(info); len(data) > 900<<10 {
		return ResourceDetail{}, errors.New("resource details exceed response limit")
	}
	return info, nil
}

func (c *Catalog) Copy(ctx context.Context, in CopyRequest) (LibraryEntry, error) {
	t, err := c.Resolve(ctx, in.Ref, LibraryQuery{})
	if err != nil {
		return LibraryEntry{}, err
	}
	name := in.Name
	if name == "" {
		name = t.Entry.Name
	}
	if name != t.Entry.Name {
		if err := renameCopy(t, name); err != nil {
			return LibraryEntry{}, err
		}
	}
	draft := ResourceDraft{SourceID: in.TargetID, Name: name, Kind: in.Ref.Kind}
	return c.write(ctx, draft, t.Files, &in.Ref)
}

// Rename only the metadata of a copy. Preserve the Markdown body verbatim.
func renameCopy(t Tree, name string) error {
	if t.Entry.Ref.Kind == "image-source" {
		return nil
	}
	for i, f := range t.Files {
		if f.RelativePath != "SKILL.md" && f.RelativePath != tfile.Filename {
			continue
		}
		body := f.Body
		var suffix []byte
		if t.Entry.Ref.Kind == "skill" {
			if f.RelativePath != "SKILL.md" {
				continue
			}
			_, body, _ = bytes.Cut(body, []byte("\n"))
			match := regexp.MustCompile(`(?m)^---\r?$`).FindIndex(body)
			if match == nil {
				return errors.New("invalid skill")
			}
			body, suffix = body[:match[0]], body[match[0]:]
		} else if f.RelativePath != tfile.Filename {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(body, &doc); err != nil || len(doc.Content) != 1 {
			return errors.New("invalid metadata")
		}
		fields := doc.Content[0].Content
		if t.Entry.Ref.Kind == "mcp" {
			var manifest tfile.File
			if err := yaml.Unmarshal(body, &manifest); err != nil || len(manifest.MCP) != 1 {
				return errors.New("invalid MCP")
			}
			manifest.MCP[0].Name = name
			data, err := yaml.Marshal(manifest)
			t.Files[i].Body = data
			return err
		}
		for j := 0; j < len(fields); j += 2 {
			if fields[j].Value == "name" {
				fields[j+1].Value = name
			}
		}
		data, err := yaml.Marshal(&doc)
		t.Files[i].Body = append(append([]byte("---\n"), data...), suffix...)
		return err
	}
	return errors.New("metadata unavailable")
}

func (c *Catalog) Save(ctx context.Context, d ResourceDraft) (LibraryEntry, error) {
	if len(d.Files) == 0 {
		return LibraryEntry{}, errors.New("draft needs files")
	}
	return c.write(ctx, d, nil, nil)
}

func (c *Catalog) write(ctx context.Context, d ResourceDraft, files []skill.File, origin *ResourceRef) (LibraryEntry, error) {
	folder := map[string]string{"skill": "skills", "image-source": "images", "mcp": "mcp"}[d.Kind]
	if folder == "" || !stores.ValidName(d.Name) || harnesskit.SensitiveText(d.Name) {
		return LibraryEntry{}, errors.New("invalid resource kind or name")
	}
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return LibraryEntry{}, errors.New("source unavailable")
	}
	defer unlock()
	s, err := c.writable(ctx, d.SourceID)
	if err != nil {
		return LibraryEntry{}, err
	}
	dest := filepath.Join(folder, d.Name)
	var expected ResourceRef
	if d.ExpectedRevision != "" {
		expected = ResourceRef{SourceID: d.SourceID, Kind: d.Kind, Path: d.Path, Revision: d.ExpectedRevision}
		t, err := c.Resolve(ctx, expected, LibraryQuery{})
		if err != nil || t.Entry.Name != d.Name {
			return LibraryEntry{}, errors.New("resource unavailable or revision changed")
		}
		dest, files = d.Path, t.Files
	} else if d.Path != "" {
		return LibraryEntry{}, errors.New("editing requires an expected revision")
	}
	root := c.Registry.Root(s.store)
	if d.ExpectedRevision == "" && d.Kind == "skill" && !realDir(filepath.Join(root, folder)) {
		inv, err := c.inventory(s)
		if err != nil || len(inv.Skills) > 0 {
			return LibraryEntry{}, errors.New("new skills directory would hide existing resources")
		}
	}
	return c.stage(ctx, s, d, files, dest, expected, origin)
}

func (c *Catalog) stage(ctx context.Context, s source, d ResourceDraft, files []skill.File, dest string, expected ResourceRef, origin *ResourceRef) (LibraryEntry, error) {
	root := c.Registry.Root(s.store)
	// A root skill includes the whole checkout. Keep staging outside that tree.
	parent, target := root, dest
	if dest == "." {
		if len(d.Files) != 1 || d.Files[0].Path != "SKILL.md" || s.store.Kind != stores.KindGit {
			return LibraryEntry{}, errors.New("edit only SKILL.md at a checkout root")
		}
		parent, target = filepath.Dir(root), filepath.Join(filepath.Base(root), "SKILL.md")
	}
	box, err := os.OpenRoot(parent)
	if err != nil {
		return LibraryEntry{}, errors.New("source unavailable")
	}
	defer box.Close()
	tmp := ".library-" + uuid.NewString()
	if err = box.Mkdir(tmp, 0700); err != nil {
		return LibraryEntry{}, errors.New("source is not writable")
	}
	defer box.RemoveAll(tmp)
	stage := filepath.Join(tmp, d.Name)
	if err = stageFiles(box, stage, files, d.Files); err != nil {
		return LibraryEntry{}, errors.New("invalid, private or unwritable resource files")
	}
	next, err := readTree(ctx, s, parent, d.Kind, filepath.Join(parent, stage))
	if err != nil || next.Entry.Name != d.Name || !next.validManifest(root, dest) {
		return LibraryEntry{}, errors.New("invalid resource metadata or missing MCP executable")
	}
	next.Entry.Ref.Path = dest
	if origin != nil {
		if _, err = box.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			return LibraryEntry{}, errors.New("copy destination already exists")
		}
		if err = c.saveOrigin(next.Entry.Ref, *origin); err != nil {
			return LibraryEntry{}, errors.New("cannot record copy origin")
		}
	}
	if dest == "." {
		stage = filepath.Join(stage, "SKILL.md")
	}
	if err = c.install(ctx, box, stage, target, expected); err != nil {
		if origin != nil {
			os.Remove(c.originPath(next.Entry.Ref))
		}
		return LibraryEntry{}, err
	}
	next.bindImage(ctx, root)
	return next.Entry, nil
}

// Local references may point to a sibling resource in the same Store. A
// build must repeat confinement checks after resolving inherited manifests.
func (t Tree) validManifest(root, dest string) bool {
	m := t.manifest
	if m == nil {
		return true
	}
	confined := func(p string) bool {
		if p == "" {
			return true
		}
		rel := filepath.Join(dest, p)
		if filepath.IsAbs(p) || !safePath(rel) || strings.Contains("/"+strings.ToLower(p)+"/", "/.git/") {
			return false
		}
		full := filepath.Join(root, rel)
		resolved, err := filepath.EvalSymlinks(full)
		return errors.Is(err, os.ErrNotExist) || err == nil && resolved == full
	}
	if !confined(m.From) {
		return false
	}
	for _, f := range m.Prompts {
		if !confined(f.File) {
			return false
		}
	}
	for _, f := range m.Skills {
		if !confined(f.Dir) {
			return false
		}
	}
	for _, server := range m.MCP {
		if privateFile([]byte(strings.Join(server.Args, " "))) {
			return false
		}
		found := false
		for _, f := range t.Files {
			if f.RelativePath == filepath.Join(server.Dir, server.Command) && f.Executable {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func stageFiles(box *os.Root, stage string, files []skill.File, changes []ResourceFile) error {
	seen := map[string]bool{}
	total := 0
	write := func(name string, body []byte, executable bool) error {
		total += len(body)
		if !safePath(name) || seen[name] || len(seen) >= skill.MaxFilesPerSkill || total > skill.MaxSkillBytes || len(body) > skill.MaxFileBytes || privateFile(body) {
			return errors.New("invalid file")
		}
		seen[name] = true
		path := filepath.Join(stage, name)
		if err := box.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if executable {
			mode = 0700
		}
		f, err := box.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		if _, err = f.Write(body); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}
	for _, change := range changes {
		if !safePath(change.Path) {
			return errors.New("invalid draft path")
		}
		if change.Omitted {
			continue
		}
		body := []byte(change.Content)
		if change.Base64 != "" {
			data, err := base64.StdEncoding.DecodeString(change.Base64)
			if err != nil || len(body) != 0 {
				return errors.New("invalid binary file")
			}
			body = data
		}
		if err := write(change.Path, body, change.Executable); err != nil {
			return err
		}
	}
	for _, f := range files {
		if !seen[f.RelativePath] {
			if err := write(f.RelativePath, f.Body, f.Executable); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Catalog) install(ctx context.Context, box *os.Root, stage, target string, expected ResourceRef) error {
	conflict := errors.New("destination changed or already exists")
	parent := filepath.Dir(target)
	if err := box.MkdirAll(parent, 0700); err != nil || !realDir(filepath.Join(box.Name(), parent)) {
		return conflict
	}
	if expected.Revision != "" {
		if _, err := c.Resolve(ctx, expected, LibraryQuery{}); err != nil {
			return conflict
		}
	} else if _, err := box.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return conflict
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if expected.Revision == "" || expected.Path == "." {
		if err := box.Rename(stage, target); err != nil {
			return conflict
		}
		return nil
	}
	backup := ".previous-" + uuid.NewString()
	if err := box.Rename(target, backup); err != nil {
		return conflict
	}
	files, _, err := skill.ReadTree(filepath.Join(box.Name(), backup), nil)
	revision, hashErr := skill.TreeHash(files)
	// Only the selected directory moves into the backup, not its sibling dependencies.
	original, _, _ := strings.Cut(expected.Revision, ":")
	if err != nil || hashErr != nil || revision != original || box.Rename(stage, target) != nil {
		if err := box.Rename(backup, target); err != nil {
			return errors.New("restore prior resource from " + backup)
		}
		return conflict
	}
	return box.RemoveAll(backup)
}
