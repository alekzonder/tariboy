package archive

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

// Limits of internal/image portable_validate.go.
const (
	maxPathBytes   = 512
	maxMembers     = 4096
	maxExpanded    = int64(256 << 20)
	roleLimitChars = 500
)

var (
	capabilityNamePattern = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9_-]*|[a-z][a-z0-9_-]{0,62}\.[a-z][a-z0-9_-]{0,62})$`)
	skillCategories       = []string{"current-store", "store", "module", "source", "absolute"}
)

// Validate verifies the complete role tree after OCI layer application.
func Validate(members []Member) (Image, error) {
	if len(members) > maxMembers {
		return Image{}, errors.New("too many image files")
	}
	byName := make(map[string]Member, len(members))
	for _, m := range members {
		if _, exists := byName[m.Name]; exists || !cleanRel(m.Name) || len(m.Name) > maxPathBytes || (m.Mode != modeFile && m.Mode != modeExecutable) {
			return Image{}, fmt.Errorf("invalid image member %q", m.Name)
		}
		byName[m.Name] = m
	}
	man, err := readManifest(byName)
	if err != nil {
		return Image{}, err
	}
	template, err := readTemplate(byName, man.PromptTemplateSHA256)
	if err != nil {
		return Image{}, err
	}
	if err := checkMembers(man, template, byName); err != nil {
		return Image{}, err
	}
	return Image{Manifest: man, Template: template, Members: members}, nil
}

func ReadMembers(r io.Reader) ([]Member, error) {
	tr := tar.NewReader(r)
	var members []Member
	seen := map[string]bool{}
	var expanded int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return members, nil
		}
		if err != nil {
			return nil, err
		}
		if err := checkHeader(h, len(members), &expanded); err != nil {
			return nil, err
		}
		if seen[h.Name] {
			return nil, fmt.Errorf("duplicate image archive member %q", h.Name)
		}
		seen[h.Name] = true
		body, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil {
			return nil, err
		}
		if int64(len(body)) != h.Size {
			return nil, fmt.Errorf("image archive member %q size mismatch", h.Name)
		}
		members = append(members, Member{Name: h.Name, Mode: h.Mode & 0o7777, Body: body})
	}
}

// checkHeader applies the image member rules to the member after count
// earlier ones and adds its size to expanded.
func checkHeader(h *tar.Header, count int, expanded *int64) error {
	if count+1 > maxMembers {
		return errors.New("image archive has too many files")
	}
	if h.Typeflag != tar.TypeReg {
		return fmt.Errorf("invalid image archive member %q: regular files only", h.Name)
	}
	if mode := h.Mode & 0o7777; mode != modeFile && mode != modeExecutable {
		return fmt.Errorf("invalid image archive member %q mode %#o", h.Name, mode)
	}
	if len(h.Name) == 0 || len(h.Name) > maxPathBytes || !cleanRel(h.Name) {
		return fmt.Errorf("invalid image archive member path %q", h.Name)
	}
	if h.Size < 0 || *expanded > maxExpanded-h.Size {
		return errors.New("image archive exceeds expanded size limit")
	}
	*expanded += h.Size
	return nil
}

// cleanRel is internal/safefs CleanRel as a predicate.
func cleanRel(name string) bool {
	if name == "" || strings.IndexByte(name, 0) >= 0 || strings.ContainsRune(name, '\\') || path.IsAbs(name) {
		return false
	}
	if path.Clean(name) != name || name == "." {
		return false
	}
	return !slices.Contains(strings.Split(name, "/"), "..")
}

func decodeStrict(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("multiple JSON values: trailing data")
	}
	return nil
}

func readManifest(members map[string]Member) (Manifest, error) {
	m, ok := members[manifestName]
	if !ok {
		return Manifest{}, errors.New("image manifest is missing")
	}
	if m.Mode != modeFile {
		return Manifest{}, errors.New("image manifest has invalid mode")
	}
	return decodeManifest(m.Body)
}

func decodeManifest(body []byte) (Manifest, error) {
	var man Manifest
	if err := decodeStrict(body, &man); err != nil {
		return Manifest{}, fmt.Errorf("invalid agent manifest: %w", err)
	}
	return man, checkManifestFields(man, body)
}

func checkManifestFields(m Manifest, body []byte) error {
	if m.SchemaVersion != 2 || m.PromptTemplateSHA256 == "" {
		return errors.New("invalid role manifest")
	}
	if len(m.MCP) > 0 && !utf8.Valid(body) {
		return errors.New("invalid MCP manifest encoding")
	}
	if err := checkRole(m.Role, body); err != nil {
		return err
	}
	seen := make(map[string]bool, len(m.Capabilities))
	for _, p := range m.Capabilities {
		if !capabilityNamePattern.MatchString(p.Name) || seen[p.Name] {
			return fmt.Errorf("invalid or duplicate schema-v2 capability name %q", p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}

// checkRole is internal/rolefile Validate on the manifest role. The JSON
// decoder replaces invalid UTF-8, so the raw manifest is checked too.
func checkRole(role *tfile.Role, body []byte) error {
	if role == nil {
		return nil
	}
	switch {
	case !utf8.Valid(body):
		return errors.New("invalid schema-v2 manifest role: manifest is not valid UTF-8")
	case strings.TrimSpace(role.Text) == "":
		return errors.New("invalid schema-v2 manifest role: text is empty")
	}
	if n := utf8.RuneCountInString(role.Text); n > roleLimitChars {
		return fmt.Errorf("invalid schema-v2 manifest role: text is %d characters, more than the limit of %d characters", n, roleLimitChars)
	}
	return nil
}

func readTemplate(members map[string]Member, wantSHA256 string) (Template, error) {
	m, ok := members[templateName]
	if !ok {
		return Template{}, errors.New("schema-v2 prompt template is missing")
	}
	if m.Mode != modeFile {
		return Template{}, errors.New("schema-v2 prompt template has invalid mode")
	}
	var template Template
	if err := decodeStrict(m.Body, &template); err != nil {
		return Template{}, fmt.Errorf("invalid schema-v2 prompt template: %w", err)
	}
	if err := validateTemplate(template); err != nil {
		return Template{}, err
	}
	if template.SHA256 != wantSHA256 {
		return Template{}, errors.New("manifest prompt template digest mismatch")
	}
	return template, nil
}

// validateTemplate is internal/image ValidatePromptTemplate.
func validateTemplate(template Template) error {
	if template.SchemaVersion != 2 {
		return fmt.Errorf("unsupported prompt template schema_version %d", template.SchemaVersion)
	}
	if len(template.Entries) > maxPromptTemplateEntries {
		return fmt.Errorf("prompt template has %d entries, maximum is %d", len(template.Entries), maxPromptTemplateEntries)
	}
	want, err := TemplateHash(template.Entries)
	if err != nil {
		return err
	}
	if template.SHA256 != want {
		return errors.New("prompt template digest mismatch")
	}
	seen := map[string]bool{}
	for i, entry := range template.Entries {
		if err := validateEntry(i, entry, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateEntry(i int, entry TemplateEntry, seen map[string]bool) error {
	switch entry.Kind {
	case "runtime":
		if !tfile.IsRuntime(entry.Runtime) || entry.ArchivePath != "" || seen["runtime:"+entry.Runtime] {
			return fmt.Errorf("invalid runtime template entry %d", i)
		}
		seen["runtime:"+entry.Runtime] = true
	case "file":
		clean := path.Clean(entry.ArchivePath)
		if entry.Runtime != "" || clean != entry.ArchivePath || !strings.HasPrefix(clean, layersPrefix) || seen[clean] || entry.Size < 0 || len(entry.SHA256) != 64 {
			return fmt.Errorf("invalid file template entry %d", i)
		}
		seen[clean] = true
	default:
		return fmt.Errorf("invalid template entry %d kind %q", i, entry.Kind)
	}
	return nil
}

// checkMembers rejects any file outside the declared role.
func checkMembers(man Manifest, template Template, members map[string]Member) error {
	want := map[string]bool{manifestName: true, templateName: true}
	if err := checkLayers(template, members, want); err != nil {
		return err
	}
	if err := checkSkills(man.Skills, members, want); err != nil {
		return err
	}
	if err := checkMCP(man.MCP, members, want); err != nil {
		return err
	}
	for name := range members {
		if !want[name] {
			return fmt.Errorf("unexpected schema-v2 image member %q", name)
		}
	}
	return nil
}

func checkLayers(template Template, members map[string]Member, want map[string]bool) error {
	var total int64
	for i, entry := range template.Entries {
		if entry.Kind != "file" {
			continue
		}
		m, ok := members[entry.ArchivePath]
		if !ok {
			return fmt.Errorf("template entry %d layer is missing", i)
		}
		if m.Mode != modeFile || int64(len(m.Body)) != entry.Size || sha256hex(m.Body) != entry.SHA256 {
			return fmt.Errorf("template entry %d layer integrity mismatch", i)
		}
		if total > maxPromptBytes-entry.Size {
			return fmt.Errorf("prompt layers exceed %d aggregate bytes", maxPromptBytes)
		}
		total += entry.Size
		want[entry.ArchivePath] = true
	}
	return nil
}

// checkSkills rebuilds every manifest skill from its members, marks them in
// want and validates the rebuilt set (internal/image checkV2PortableSkills).
func checkSkills(skills []skill.Metadata, members map[string]Member, want map[string]bool) error {
	prepared := make([]skill.Prepared, 0, len(skills))
	roots := make(map[string]bool, len(skills))
	for i, meta := range skills {
		if meta.Source == "" || !slices.Contains(skillCategories, meta.Category) || meta.ArchiveRoot != skillsPrefix+meta.Name || roots[meta.ArchiveRoot] {
			return fmt.Errorf("invalid schema-v2 skill metadata at index %d", i)
		}
		roots[meta.ArchiveRoot] = true
		files := treeFiles(meta.ArchiveRoot, members, want)
		if err := skill.ValidatePrepared(meta, files); err != nil {
			return fmt.Errorf("invalid schema-v2 skill %q: %w", meta.Name, err)
		}
		prepared = append(prepared, skill.Prepared{Metadata: meta, Files: files})
	}
	return skill.ValidateSet(prepared)
}

// treeFiles collects the members under the archive root, sorted by
// relative path, and marks them in want.
func treeFiles(root string, members map[string]Member, want map[string]bool) []skill.File {
	prefix := root + "/"
	var files []skill.File
	for name, m := range members {
		rel, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		files = append(files, skill.File{
			RelativePath: rel,
			Size:         int64(len(m.Body)),
			SHA256:       sha256hex(m.Body),
			Executable:   m.Mode == modeExecutable,
			Body:         m.Body,
		})
		want[name] = true
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
	return files
}
