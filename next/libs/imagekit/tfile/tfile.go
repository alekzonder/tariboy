// Package tfile parses Tariboyfile.yaml (schema v2 and v3), flattens extends
// and resolves local entries. Remote entries are fetched by the source
// package.
package tfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"gopkg.in/yaml.v3"
)

// Filename is looked up when a parser is given a directory.
const Filename = "Tariboyfile.yaml"

const (
	maxSkillEntries  = 128
	maxPromptEntries = 1024
	maxFileSize      = 4 << 20
	onlyTariboy      = "tariboy"
	modulesPrefix    = "$MODULES/"
)

// runtimeNames are the runtime placeholders of internal/imagecontract.
var runtimeNames = []string{
	"identity", "goal", "workdir", "context", "messages",
	"awaiting-replies", "user-prompt", "one-shot",
}

// IsRuntime reports whether name is a runtime placeholder.
func IsRuntime(name string) bool {
	return slices.Contains(runtimeNames, name)
}

// Capability is a capability declaration. tbox keeps it and never runs it.
type Capability struct {
	Name string `yaml:"name"`
}

// SkillEntry is one skills[] item. BaseDir is the directory of the
// Tariboyfile that declared it; it is not read from YAML.
type SkillEntry struct {
	position
	Dir     string `yaml:"dir,omitempty"`
	Git     string `yaml:"git,omitempty"`
	Path    string `yaml:"path,omitempty"`
	Ref     string `yaml:"ref,omitempty"`
	URL     string `yaml:"url,omitempty"`
	Only    string `yaml:"only,omitempty"`
	BaseDir string `yaml:"-"`
}

// PromptEntry is one prompts[] item. BaseDir is the directory of the
// Tariboyfile that declared it; it is not read from YAML.
type PromptEntry struct {
	position
	layerSource string // Archive metadata only. File still controls resolution and scope.

	File    string `yaml:"file,omitempty"`
	Git     string `yaml:"git,omitempty"`
	Path    string `yaml:"path,omitempty"`
	Ref     string `yaml:"ref,omitempty"`
	URL     string `yaml:"url,omitempty"`
	Runtime string `yaml:"runtime,omitempty"`
	Only    string `yaml:"only,omitempty"`
	BaseDir string `yaml:"-"`
}

// File is a parsed Tariboyfile.
type File struct {
	Dir           string        `yaml:"-"`
	SchemaVersion int           `yaml:"schema_version"`
	ImageVersion  string        `yaml:"image_version,omitempty"`
	Extends       []string      `yaml:"extends,omitempty"`
	Capabilities  []Capability  `yaml:"capabilities"`
	Skills        []SkillEntry  `yaml:"skills"`
	Prompts       []PromptEntry `yaml:"prompts"`
	// Remap is the path remap LoadWith was given; nil for none. Resolvers of
	// the file's entries pass it on.
	Remap Remap `yaml:"-"`
}

// Parse reads and validates the Tariboyfile at path, or in path when it is a
// directory.
func Parse(path string) (*File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		path = filepath.Join(path, Filename)
	}
	data, err := fsafe.ReadFileNoFollow(path, maxFileSize)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, diagnostickit.New("image.manifest_not_found", "Tariboyfile.yaml does not exist").WithFile(Filename).WithHint("Create Tariboyfile.yaml or choose the correct source directory.").WithCause(err)
		}
		return nil, diagnostickit.New("image.access", "Cannot read Tariboyfile.yaml").WithFile(Filename).WithHint("Check file permissions, type and size.").WithCause(err)
	}
	var fields map[string]yaml.Node
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return nil, decodeFailure(err, nil)
	}
	out, err := decode(path, data, fields)
	if err != nil {
		return nil, err
	}
	if err := validateVersionField(fields); err != nil {
		return nil, schemaFailure("image_version", fields["image_version"].Line, err)
	}
	if err := out.validate(fields); err != nil {
		return nil, err
	}
	for i := range out.Skills {
		out.Skills[i].BaseDir = out.Dir
		out.Skills[i].position = entry(fields["skills"], "skills", i)
	}
	for i := range out.Prompts {
		out.Prompts[i].BaseDir = out.Dir
		out.Prompts[i].position = entry(fields["prompts"], "prompts", i)
	}
	return out, nil
}

func decode(path string, data []byte, fields map[string]yaml.Node) (*File, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var out File
	if err := dec.Decode(&out); err != nil {
		return nil, decodeFailure(err, fields)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = errors.New("multiple YAML documents are not allowed")
		}
		return nil, decodeFailure(err, fields)
	}
	out.Dir = filepath.Dir(path)
	return &out, nil
}

func (f *File) validate(fields map[string]yaml.Node) error {
	if f.SchemaVersion != 2 && f.SchemaVersion != 3 {
		return schemaFailure("schema_version", fields["schema_version"].Line, fmt.Errorf("schema_version must be 2 or 3, got %d", f.SchemaVersion))
	}
	if err := validateExtends(f.Extends); err != nil {
		return schemaFailure("extends", fields["extends"].Line, err)
	}
	if err := validateCapabilities(f.Capabilities); err != nil {
		return schemaFailure("capabilities", fields["capabilities"].Line, err)
	}
	if len(f.Skills) > maxSkillEntries {
		return schemaFailure("skills", fields["skills"].Line, fmt.Errorf("skills has %d entries, maximum is %d", len(f.Skills), maxSkillEntries))
	}
	if len(f.Prompts) > maxPromptEntries {
		return schemaFailure("prompts", fields["prompts"].Line, fmt.Errorf("prompts has %d entries, maximum is %d", len(f.Prompts), maxPromptEntries))
	}
	for i, s := range f.Skills {
		if err := validateSkill(f.SchemaVersion, s); err != nil {
			pos := entry(fields["skills"], "skills", i)
			return schemaFailure(pos.field, pos.line, err)
		}
	}
	seenRuntime := map[string]bool{}
	for i, p := range f.Prompts {
		if err := validatePrompt(f.SchemaVersion, p, seenRuntime); err != nil {
			pos := entry(fields["prompts"], "prompts", i)
			return schemaFailure(pos.field, pos.line, err)
		}
	}
	return nil
}

func validateExtends(extends []string) error {
	for i, parent := range extends {
		if !strings.HasPrefix(parent, "./") && !strings.HasPrefix(parent, "../") && !filepath.IsAbs(parent) {
			return fmt.Errorf("extends[%d]: path %q must use ./, ../, or an absolute path", i, parent)
		}
	}
	return nil
}

func validateCapabilities(capabilities []Capability) error {
	seen := map[string]bool{}
	for i, p := range capabilities {
		if p.Name == "" {
			return fmt.Errorf("capabilities[%d]: name is required", i)
		}
		if seen[p.Name] {
			return fmt.Errorf("capabilities[%d]: duplicate capability %q", i, p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}

func count(values ...string) int {
	n := 0
	for _, v := range values {
		if v != "" {
			n++
		}
	}
	return n
}

// validateRemote checks the git/path/ref/url/only fields shared by skills and
// prompts. Schema v2 allows none of them.
func validateRemote(schema int, git, path, ref, url, only string) error {
	if schema == 2 {
		if count(git, path, ref, url, only) > 0 {
			return errors.New("git, path, ref, url and only need schema_version 3")
		}
		return nil
	}
	if only != "" && only != onlyTariboy {
		return fmt.Errorf("only must be %q, got %q", onlyTariboy, only)
	}
	if git != "" && path == "" {
		return errors.New("path is required with git")
	}
	if git == "" && (path != "" || ref != "") {
		return errors.New("path and ref are allowed only with git")
	}
	return nil
}

func validateSkill(schema int, s SkillEntry) error {
	if err := validateRemote(schema, s.Git, s.Path, s.Ref, s.URL, s.Only); err != nil {
		return err
	}
	if count(s.Dir, s.Git, s.URL) != 1 {
		return errors.New("exactly one of dir, git or url is required")
	}
	if schema == 3 && strings.HasPrefix(s.Dir, modulesPrefix) && s.Only != onlyTariboy {
		return fmt.Errorf("dir %q needs only: %s", s.Dir, onlyTariboy)
	}
	return nil
}

func validatePrompt(schema int, p PromptEntry, seenRuntime map[string]bool) error {
	if err := validateRemote(schema, p.Git, p.Path, p.Ref, p.URL, p.Only); err != nil {
		return err
	}
	if count(p.File, p.Git, p.URL, p.Runtime) != 1 {
		return errors.New("exactly one of file, git, url or runtime is required")
	}
	if schema == 3 && strings.HasPrefix(p.File, modulesPrefix) && p.Only != onlyTariboy {
		return fmt.Errorf("file %q needs only: %s", p.File, onlyTariboy)
	}
	if p.Runtime == "" {
		return nil
	}
	if !IsRuntime(p.Runtime) {
		return fmt.Errorf("unknown runtime placeholder %q", p.Runtime)
	}
	if seenRuntime[p.Runtime] {
		return fmt.Errorf("duplicate runtime placeholder %q", p.Runtime)
	}
	seenRuntime[p.Runtime] = true
	return nil
}

// ForTbox returns a copy without entries marked only: tariboy and without
// runtime prompts. Capabilities are emptied.
func (f *File) ForTbox() *File {
	out := *f
	out.Capabilities = []Capability{}
	out.Skills = []SkillEntry{}
	out.Prompts = []PromptEntry{}
	out.Extends = slices.Clone(f.Extends)
	for _, s := range f.Skills {
		if s.Only != onlyTariboy {
			out.Skills = append(out.Skills, s)
		}
	}
	for _, p := range f.Prompts {
		if p.Only != onlyTariboy && p.Runtime == "" {
			out.Prompts = append(out.Prompts, p)
		}
	}
	return &out
}

// Role is the manifest field "role" (same JSON as internal/rolefile).
type Role struct {
	Text string `json:"text"`
}

const (
	roleFileName   = "ROLE.md"
	roleLimitChars = 500
)

// RoleRead reads dir/ROLE.md without following a symlink. A missing file or
// one of white space only returns nil, nil.
func RoleRead(dir string) (*Role, error) {
	body, err := fsafe.ReadFileNoFollow(filepath.Join(dir, roleFileName), maxFileSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", roleFileName, err)
	}
	return roleFromBytes(body)
}

func roleFromBytes(body []byte) (*Role, error) {
	text := string(body)
	if !utf8.Valid(body) {
		return nil, errors.New("ROLE.md is not valid UTF-8")
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if n := len([]rune(text)); n > roleLimitChars {
		return nil, fmt.Errorf("%s is %d characters, more than the limit of %d characters", roleFileName, n, roleLimitChars)
	}
	return &Role{Text: text}, nil
}
