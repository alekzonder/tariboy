package image

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/rolefile"
	"github.com/alekzonder/tariboy/libs/imagekit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var archiveBaseCleaner = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

const maxV2PromptBytes = int64(32 << 20)

type preparedV2 struct {
	capabilities []ManifestCapability
	skills       []imagekit.PreparedSkill
	entries      []TemplateEntry
	layers       map[string][]byte
	template     PromptTemplate
}

func prepareV2(src *imagefile.V2, roots imagefile.ResolveRoots, resolver imagecontract.ExternalResolver) (preparedV2, error) {
	if src == nil || src.SchemaVersion != 2 {
		return preparedV2{}, fmt.Errorf("schema-v2 source is required")
	}
	if len(src.Extends) > 0 {
		return preparedV2{}, errors.New(imagefile.ExtendsUnassembledMessage)
	}
	capabilities, err := prepareV2Capabilities(src.Capabilities, resolver)
	if err != nil {
		return preparedV2{}, err
	}
	skills, sourceSkills, err := prepareV2Skills(src, roots)
	if err != nil {
		return preparedV2{}, err
	}
	if err := imagekit.ValidateSkills(skills); err != nil {
		return preparedV2{}, err
	}
	if err := validateV2Contract(capabilities, skills, src.Prompts, resolver); err != nil {
		return preparedV2{}, err
	}
	promptRoots := roots
	promptRoots.SourceSkills = sourceSkills
	entries, layers, err := prepareV2Prompts(src, promptRoots)
	if err != nil {
		return preparedV2{}, err
	}
	if entries == nil {
		entries = []TemplateEntry{}
	}
	hash, err := templateHash(entries)
	if err != nil {
		return preparedV2{}, err
	}
	template := PromptTemplate{SchemaVersion: 2, Entries: entries, SHA256: hash}
	return preparedV2{capabilities: capabilities, skills: skills, entries: entries, layers: layers, template: template}, nil
}

func prepareV2Capabilities(sources []imagefile.V2Capability, resolver imagecontract.ExternalResolver) ([]ManifestCapability, error) {
	capabilities := make([]ManifestCapability, 0, len(sources))
	for _, capability := range sources {
		if err := imagecontract.ValidateCapability(capability.Name, resolver); err != nil {
			return nil, err
		}
		capabilities = append(capabilities, ManifestCapability{Name: capability.Name})
	}
	return capabilities, nil
}

// prepareV2Skills loads each declared skill. It also returns the source skill
// roots prompts resolve against: roots.SourceSkills when set, left unchanged,
// otherwise the relative skill directories it just resolved.
func prepareV2Skills(src *imagefile.V2, roots imagefile.ResolveRoots) ([]imagekit.PreparedSkill, map[string]string, error) {
	skills := make([]imagekit.PreparedSkill, 0, len(src.Skills))
	sourceSkills := roots.SourceSkills
	if sourceSkills == nil {
		sourceSkills = make(map[string]string)
	}
	for i, skill := range src.Skills {
		resolved, err := imagefile.ResolveSkillDirectory(src.Dir, skill.Dir, roots)
		if err != nil {
			return nil, nil, fmt.Errorf("skills[%d]: %w", i, err)
		}
		prepared, err := imagekit.PrepareSkill(resolved.Path, resolved.CanonicalPath, resolved.Source, resolved.Category, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("skills[%d]: %w", i, err)
		}
		skills = append(skills, prepared)
		if roots.SourceSkills == nil && (strings.HasPrefix(skill.Dir, "./") || strings.HasPrefix(skill.Dir, "../")) {
			sourceSkills[skill.Dir] = resolved.Path
		}
	}
	return skills, sourceSkills, nil
}

func validateV2Contract(capabilities []ManifestCapability, skills []imagekit.PreparedSkill, prompts []imagefile.PromptEntry, resolver imagecontract.ExternalResolver) error {
	contract := imagecontract.Input{Capabilities: make([]string, 0, len(capabilities)), Skills: make([]imagecontract.Skill, 0, len(skills))}
	for _, capability := range capabilities {
		contract.Capabilities = append(contract.Capabilities, capability.Name)
	}
	for _, skill := range skills {
		executables := make(map[string]bool)
		for _, file := range skill.Files {
			if file.Executable {
				executables[file.RelativePath] = true
			}
		}
		contract.Skills = append(contract.Skills, imagecontract.Skill{Name: skill.Metadata.Name, Executables: executables})
	}
	for _, prompt := range prompts {
		if prompt.Runtime != "" {
			contract.Runtimes = append(contract.Runtimes, prompt.Runtime)
		}
	}
	return imagecontract.Validate(contract, resolver)
}

// prepareV2Prompts turns the prompts of src into template entries and the
// bodies of their file layers, keyed by archive path.
func prepareV2Prompts(src *imagefile.V2, roots imagefile.ResolveRoots) ([]TemplateEntry, map[string][]byte, error) {
	entries := make([]TemplateEntry, 0, len(src.Prompts))
	layers := map[string][]byte{}
	var totalPromptBytes int64
	for i, prompt := range src.Prompts {
		if prompt.Runtime != "" {
			entries = append(entries, TemplateEntry{Kind: "runtime", Runtime: prompt.Runtime})
			continue
		}
		resolved, err := imagefile.ResolvePromptFile(src.Dir, prompt.File, roots)
		if err != nil {
			return nil, nil, fmt.Errorf("prompts[%d]: %w", i, err)
		}
		body, err := os.ReadFile(resolved.Path)
		if err != nil {
			return nil, nil, err
		}
		if int64(len(body)) != resolved.Size || sha256hex(body) != resolved.SHA256 {
			return nil, nil, fmt.Errorf("prompts[%d]: source changed while building", i)
		}
		if totalPromptBytes > maxV2PromptBytes-resolved.Size {
			return nil, nil, fmt.Errorf("prompt layers exceed %d aggregate bytes", maxV2PromptBytes)
		}
		totalPromptBytes += resolved.Size
		base := archiveBaseCleaner.ReplaceAllString(filepath.Base(resolved.Path), "-")
		archivePath := fmt.Sprintf("prompt/layers/%03d-%s", i, base)
		layers[archivePath] = body
		entries = append(entries, TemplateEntry{Kind: "file", Source: resolved.Source, Category: resolved.Category, ArchivePath: archivePath, Size: resolved.Size, SHA256: resolved.SHA256})
	}
	return entries, layers, nil
}

type ValidationV2 struct {
	Template PromptTemplate           `json:"template"`
	Skills   []imagekit.SkillMetadata `json:"skills"`
}

func manifestSkills(prepared []imagekit.PreparedSkill) []imagekit.SkillMetadata {
	out := make([]imagekit.SkillMetadata, 0, len(prepared))
	for _, skill := range prepared {
		out = append(out, skill.Metadata)
	}
	return out
}

func ValidateV2Detailed(src *imagefile.V2, roots imagefile.ResolveRoots, resolver imagecontract.ExternalResolver) (ValidationV2, error) {
	prepared, err := prepareV2(src, roots, resolver)
	if err != nil {
		return ValidationV2{}, err
	}
	return ValidationV2{Template: prepared.template, Skills: manifestSkills(prepared.skills)}, nil
}

func ValidateV2(src *imagefile.V2, roots imagefile.ResolveRoots, resolver imagecontract.ExternalResolver) (PromptTemplate, error) {
	validated, err := ValidateV2Detailed(src, roots, resolver)
	if err != nil {
		return PromptTemplate{}, err
	}
	return validated.Template, nil
}

// BuildSourceError identifies a diagnostic about the supplied image source.
// Callers can report it without disclosing errors from writing the archive or tags.
type BuildSourceError struct{ Err error }

func (e *BuildSourceError) Error() string { return e.Err.Error() }
func (e *BuildSourceError) Unwrap() error { return e.Err }

// BuildV2 is the one schema-v2 build mechanism. Operators, agents, Store
// sources and team imports all publish through it. It stores the archive under
// its content digest; a rebuild of an image_version that exists with other
// content fails with VersionConflictError (see Store.publish). Callers that
// accept a user-supplied ref screen it with BuildRefs or IsReserved first.
func BuildV2(src *imagefile.V2, roots imagefile.ResolveRoots, ref Ref, store *Store, clock func() time.Time, resolver imagecontract.ExternalResolver) (Manifest, error) {
	manifest, _, err := buildV2(src, roots, ref, store, clock, resolver, nil, PublishOptions{})
	return manifest, err
}

// BuildV2Publish builds through BuildV2 under opts and also returns the ids of
// the same image_version a forced build replaced.
func BuildV2Publish(src *imagefile.V2, roots imagefile.ResolveRoots, ref Ref, store *Store, clock func() time.Time, resolver imagecontract.ExternalResolver, opts PublishOptions) (Manifest, []string, error) {
	return buildV2(src, roots, ref, store, clock, resolver, nil, opts)
}

// BuildV2Archive builds through BuildV2 and also returns the published archive
// bytes, so a caller can move other tags onto the same content.
func BuildV2Archive(src *imagefile.V2, roots imagefile.ResolveRoots, ref Ref, store *Store, clock func() time.Time, resolver imagecontract.ExternalResolver) (Manifest, []byte, error) {
	var archive []byte
	manifest, _, err := buildV2(src, roots, ref, store, clock, resolver, &archive, PublishOptions{})
	return manifest, archive, err
}

func buildV2(src *imagefile.V2, roots imagefile.ResolveRoots, ref Ref, store *Store, clock func() time.Time, resolver imagecontract.ExternalResolver, archiveOut *[]byte, opts PublishOptions) (Manifest, []string, error) {
	prepared, err := prepareV2(src, roots, resolver)
	if err != nil {
		return Manifest{}, nil, &BuildSourceError{Err: err}
	}
	manifest := Manifest{SchemaVersion: 2, ImageVersion: src.ImageVersion, Name: ref.Name, Tag: ref.Tag, BuiltAt: clock().UTC().Format(modproto.TimeLayout), Capabilities: prepared.capabilities, Skills: manifestSkills(prepared.skills), PromptTemplateSHA256: prepared.template.SHA256}
	if manifest.Capabilities == nil {
		manifest.Capabilities = []ManifestCapability{}
	}
	if manifest.Skills == nil {
		manifest.Skills = []imagekit.SkillMetadata{}
	}
	if manifest.Role, err = rolefile.Read(src.Dir); err != nil {
		return Manifest{}, nil, &BuildSourceError{Err: err}
	}
	digest, replaced, err := store.writeV2Archive(ref, manifest, prepared.template, prepared.layers, prepared.skills, archiveOut, opts)
	if err != nil {
		return Manifest{}, nil, err
	}
	manifest.ID, manifest.Digest = digest, digest
	return manifest, replaced, nil
}

func (s *Store) writeV2Archive(ref Ref, man Manifest, template PromptTemplate, layers map[string][]byte, skills []imagekit.PreparedSkill, archiveOut *[]byte, opts PublishOptions) (string, []string, error) {
	if err := checkRef(ref); err != nil {
		return "", nil, err
	}
	m := imagekit.Manifest{
		SchemaVersion: man.SchemaVersion, ImageVersion: man.ImageVersion, Name: man.Name,
		BuiltAt: man.BuiltAt, Role: (*imagekit.Role)(man.Role), PromptTemplateSHA256: template.SHA256,
		Capabilities: make([]imagekit.Capability, 0, len(man.Capabilities)),
	}
	for _, p := range man.Capabilities {
		m.Capabilities = append(m.Capabilities, imagekit.Capability{Name: p.Name})
	}
	var files []imagekit.Member
	for _, entry := range template.Entries {
		if entry.Kind == "file" {
			files = append(files, imagekit.Member{Name: entry.ArchivePath, Mode: 0600, Body: layers[entry.ArchivePath]})
		}
	}
	img, err := imagekit.Assemble(m, template, files, skills)
	if err != nil {
		return "", nil, err
	}
	stageDir := s.refs().NameDir(ref.Name)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.CreateTemp(stageDir, "."+ref.Tag+"-*.tmp")
	if err != nil {
		return "", nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := img.Write(tmp); err != nil {
		tmp.Close()
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		return "", nil, err
	}
	return s.publishArchive(ref, tmpName, archiveOut, opts)
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
