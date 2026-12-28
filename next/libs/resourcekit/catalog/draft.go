package library

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

// Standard shebangs describe the interpreter, not a local dependency.
var shebang = regexp.MustCompile(`^#!(/bin/(ba)?sh|/usr/bin/env [a-zA-Z0-9._-]+)\r?\n`)
var hostPath = regexp.MustCompile(`(?i)(^|[^a-z0-9_./-])(/[^/\s]|[a-z]:[\\/]|~/)|\$\{?[A-Z_][A-Z_0-9]*`)

func portableText(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 && !privateFile(data) && !hostPath.Match(data)
}

func portableTree(tree Tree) ([]ResourceFile, bool) {
	dir := "skills/" + tree.Entry.Name
	prefix := ""
	if tree.Entry.Ref.Kind == "mcp" {
		prefix = strings.TrimPrefix(tree.MCP.Dir, "./") + "/"
		dir = "mcp/" + tree.Entry.Name
		if !portableText([]byte(strings.Join(tree.MCP.Args, " "))) {
			return nil, false
		}
	}
	var files []ResourceFile
	for _, f := range tree.Files {
		name, ok := strings.CutPrefix(f.RelativePath, prefix)
		if !ok {
			continue
		}
		data := f.Body
		if f.Executable {
			data = shebang.ReplaceAll(data, nil)
		}
		if !safePath(name) || !portableText(data) || !portableText([]byte(name)) || strings.HasPrefix(path.Base(name), ".env") {
			return nil, false
		}
		files = append(files, ResourceFile{Path: path.Join(dir, name), Content: string(f.Body), Executable: f.Executable})
	}
	return files, len(files) > 0
}

func ImageDraft(name, instructions, digest string, included []LibraryEntry, trees []Tree) (ResourceDraft, error) {
	if !stores.ValidName(name) || harnesskit.SensitiveText(name) || !portableText([]byte(instructions)) {
		return ResourceDraft{}, errors.New("invalid or private role details")
	}
	d := ResourceDraft{SourceID: "my", Kind: "image-source", Name: name, Exclusions: []string{"Conversation and attachments", "Credentials, environment variables and host paths", "Thread permissions and MCP approvals"}}
	manifest := tfile.File{SchemaVersion: 4}
	if digest != "" {
		manifest.From = "sha256:" + digest
	}
	used := map[string]bool{}
	for _, e := range included {
		used[e.Ref.Kind+"/"+e.Name] = true
		if e.Ref.Kind == "mcp" {
			manifest.SchemaVersion = 5
		}
	}
	if instructions != "" {
		d.Files = append(d.Files, ResourceFile{Path: "instructions.md", Content: instructions})
		manifest.Prompts = []tfile.PromptEntry{{File: "./instructions.md"}}
	}
	for _, tree := range trees {
		e := tree.Entry
		key := e.Ref.Kind + "/" + e.Name
		if used[key] {
			return ResourceDraft{}, errors.New("duplicate resource name")
		}
		used[key] = true
		files, ok := portableTree(tree)
		if !ok {
			d.Exclusions = append(d.Exclusions, e.Name+" — contains private, binary or host-specific data")
			continue
		}
		d.Files = append(d.Files, files...)
		if e.Ref.Kind == "skill" {
			manifest.Skills = append(manifest.Skills, tfile.SkillEntry{Dir: "./skills/" + e.Name})
		} else {
			manifest.SchemaVersion = 5
			server := tree.MCP
			server.Dir = "./mcp/" + e.Name
			manifest.MCP = append(manifest.MCP, server)
		}
	}
	raw, err := tfile.Marshal(&manifest)
	if err != nil {
		return ResourceDraft{}, err
	}
	if _, err := tfile.ParseBytes(tfile.Filename, raw); err != nil {
		return ResourceDraft{}, err
	}
	d.Files = append([]ResourceFile{{Path: tfile.Filename, Content: string(raw)}}, d.Files...)
	if data, _ := json.Marshal(d); len(data) > 900<<10 || len(d.Files) > skill.MaxFilesPerSkill {
		return ResourceDraft{}, errors.New("image draft exceeds limits")
	}
	return d, nil
}

type ImageDraftRequest struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Instructions string        `json:"instructions,omitempty"`
	Resources    []ResourceRef `json:"resources,omitempty"`
}

type Environment struct {
	CWD      string         `json:"cwd"`
	Digest   string         `json:"digest"`
	Added    []LibraryEntry `json:"added"`
	Native   []LibraryEntry `json:"native"`
	Included []LibraryEntry `json:"included"`
}

func (s *Catalog) Draft(ctx context.Context, provider string, req ImageDraftRequest, env Environment) (ResourceDraft, error) {
	var trees []Tree
	for _, ref := range req.Resources {
		match := func(e LibraryEntry) bool { return e.Ref == ref }
		if !slices.ContainsFunc(env.Added, match) && !slices.ContainsFunc(env.Native, match) {
			return ResourceDraft{}, errors.New("resource not selected")
		}
		ref.SourceID = strings.TrimPrefix(ref.SourceID, "module:"+provider+":")
		tree, err := s.Resolve(ctx, ref, LibraryQuery{CWD: env.CWD})
		if err != nil {
			return ResourceDraft{}, err
		}
		trees = append(trees, tree)
	}
	return ImageDraft(req.Name, req.Instructions, env.Digest, env.Included, trees)
}
