package image

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/portablearchive"
	"github.com/alekzonder/tariboy/internal/rolefile"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/libs/imagekit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var portableCapabilityName = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9_-]*|[a-z][a-z0-9_-]{0,62}\.[a-z][a-z0-9_-]{0,62})$`)

const MaxPortableImageCompressed = modproto.MaxImageArtifactBytes

// portableImageLimits bounds the members of a runnable image archive. The
// allowed member types and modes are portablearchive.MemberRules rows for
// portablearchive.FormatImage.
var portableImageLimits = portablearchive.MemberLimits{
	MaxPathBytes: 512,
	MaxMembers:   4096,
	MaxExpanded:  256 << 20,
}

// portableMemberError keeps this package's texts for a member that
// portablearchive.MemberChecker refuses.
func portableMemberError(h *tar.Header, err error) error {
	switch {
	case errors.Is(err, portablearchive.ErrMemberCount):
		return errors.New("image archive has too many files")
	case errors.Is(err, portablearchive.ErrMemberType):
		return fmt.Errorf("invalid image archive member %q: regular files only", h.Name)
	case errors.Is(err, portablearchive.ErrMemberMode):
		return fmt.Errorf("invalid image archive member %q mode %#o", h.Name, h.Mode&0o7777)
	case errors.Is(err, portablearchive.ErrMemberPath):
		return fmt.Errorf("invalid image archive member path %q", h.Name)
	case errors.Is(err, portablearchive.ErrMemberSize):
		return errors.New("image archive exceeds expanded size limit")
	}
	return err
}

// v2PortableManifest is the strict schema of manifest.json inside a v2
// archive, decoded with unknown fields rejected. It is not a copy of
// Manifest, which also carries runtime fields such as digest, harness and layers.
type v2PortableManifest struct {
	SchemaVersion        int                      `json:"schema_version"`
	ImageVersion         string                   `json:"image_version,omitempty"`
	ID                   string                   `json:"id,omitempty"`
	Name                 string                   `json:"name"`
	Tag                  string                   `json:"tag,omitempty"`
	BuiltAt              string                   `json:"built_at"`
	Capabilities         []v2PortableCapability   `json:"capabilities"`
	Skills               []imagekit.SkillMetadata `json:"skills"`
	PromptTemplateSHA256 string                   `json:"prompt_template_sha256"`
	Role                 *rolefile.Role           `json:"role,omitempty"`
}

// validatePortableRole checks the optional role of a manifest. The JSON
// decoder replaces invalid UTF-8 with U+FFFD, so the raw manifest bytes are
// checked too.
func validatePortableRole(role *rolefile.Role, manifestBody []byte) error {
	if role == nil {
		return nil
	}
	if !utf8.Valid(manifestBody) {
		return errors.New("invalid schema-v2 manifest role: manifest is not valid UTF-8")
	}
	if err := rolefile.Validate(*role); err != nil {
		return fmt.Errorf("invalid schema-v2 manifest role: %w", err)
	}
	return nil
}

type v2PortableCapability struct {
	Name string `json:"name"`
}

// archivePassHook, when set by a test in this package, is called once for every
// pass that decompresses and reads an image archive.
var archivePassHook func()

func noteArchivePass() {
	if archivePassHook != nil {
		archivePassHook()
	}
}

// portableImageMember is one regular file of a validated image archive. body
// is the member's bytes in the decompressed archive held in memory.
type portableImageMember struct {
	name       string
	typ        byte
	mode       int64 // permission bits of the tar header mode
	headerMode int64 // the tar header mode as written
	body       []byte
}

// portableArchive is the parsed form of a validated image archive. Callers
// that unpack or rewrite the archive work from it instead of reading the
// archive again.
type portableArchive struct {
	members map[string]portableImageMember
	order   []string // member names in archive order
}

// validatePortableArchive validates the runnable inner archive before it can
// enter the immutable Store or be unpacked into an agent directory, and
// returns its parsed members.
func validatePortableArchive(archive []byte, ref Ref) (Manifest, portableArchive, error) {
	return validatePortableArchiveContract(archive, ref, nil, false)
}

func validatePortableArchiveContract(archive []byte, ref Ref, resolver imagecontract.ExternalResolver, enforceContract bool) (Manifest, portableArchive, error) {
	members, order, err := readPortableMembers(archive)
	if err != nil {
		return Manifest{}, portableArchive{}, err
	}
	manifest, err := validatePortableMembers(archive, members, ref, resolver, enforceContract)
	if err != nil {
		return Manifest{}, portableArchive{}, err
	}
	return manifest, portableArchive{members: members, order: order}, nil
}

// readPortableMembers decompresses archive once and checks every member
// against the image member rules.
func readPortableMembers(archive []byte) (map[string]portableImageMember, []string, error) {
	if int64(len(archive)) > MaxPortableImageCompressed {
		return nil, nil, errors.New("image archive exceeds compressed size limit")
	}
	return readImageMembers(bytes.NewReader(archive))
}

// readImageMembers is readPortableMembers without the compressed size limit,
// which bounds only archives that cross a host boundary.
func readImageMembers(archive io.Reader) (map[string]portableImageMember, []string, error) {
	noteArchivePass()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, nil, err
	}
	defer gz.Close()

	members := make(map[string]portableImageMember)
	var order []string
	tr := tar.NewReader(gz)
	checker := portablearchive.MemberChecker{Format: portablearchive.FormatImage, Limits: portableImageLimits}
	for {
		h, nextErr := tr.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return nil, nil, nextErr
		}
		if err := checker.Check(h); err != nil {
			return nil, nil, portableMemberError(h, err)
		}
		clean, cleanErr := safefs.CleanRel(h.Name)
		if cleanErr != nil {
			return nil, nil, fmt.Errorf("invalid image archive member path %q", h.Name)
		}
		if _, duplicate := members[clean]; duplicate {
			return nil, nil, fmt.Errorf("duplicate image archive member %q", clean)
		}
		body, readErr := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if readErr != nil {
			return nil, nil, readErr
		}
		if int64(len(body)) != h.Size {
			return nil, nil, fmt.Errorf("image archive member %q size mismatch", clean)
		}
		members[clean] = portableImageMember{name: clean, typ: h.Typeflag, mode: h.Mode & 0o7777, headerMode: h.Mode, body: body}
		order = append(order, clean)
	}
	return members, order, nil
}

// validatePortableMembers checks the manifest and the member set of a parsed
// archive and returns the manifest the archive declares for ref.
func validatePortableMembers(archive []byte, members map[string]portableImageMember, ref Ref, resolver imagecontract.ExternalResolver, enforceContract bool) (Manifest, error) {

	manifestMember, ok := members["manifest.json"]
	if !ok {
		return Manifest{}, errors.New("image manifest is missing")
	}
	if manifestMember.mode != 0o600 {
		return Manifest{}, errors.New("image manifest has invalid mode")
	}
	var manifest Manifest
	manifestBody := manifestMember.body
	if err := decodeStrictMember(manifestBody, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest of %s: %w", ref.String(), err)
	}
	if !IsLegacyV1(manifest) && manifest.SchemaVersion != ManifestSchemaVersion {
		return Manifest{}, fmt.Errorf("unsupported image schema_version %d", manifest.SchemaVersion)
	}
	if manifest.Name != ref.Name {
		return Manifest{}, fmt.Errorf("archive image %s does not match %s", manifest.Name, ref.String())
	}
	manifest.Tag = ref.Tag
	if manifest.SchemaVersion == 2 {
		if err := validateV2PortableMembers(manifestBody, members, ref, &manifest, resolver, enforceContract); err != nil {
			return Manifest{}, err
		}
	} else {
		for _, required := range []string{"PROMPT.md", "PROMPT_TAIL.md", "BODY.md"} {
			if _, ok := members[required]; !ok {
				return Manifest{}, fmt.Errorf("schema-v1 image member %q is missing", required)
			}
		}
		for name := range members {
			if name != "manifest.json" && name != "PROMPT.md" && name != "PROMPT_TAIL.md" && name != "BODY.md" && !strings.HasPrefix(name, "skills/") {
				return Manifest{}, fmt.Errorf("unexpected schema-v1 image member %q", name)
			}
		}
	}
	digest, err := archiveDigest(manifest, func() (map[string]portableImageMember, error) { return members, nil }, func() (string, error) {
		sum := sha256.Sum256(archive)
		return hex.EncodeToString(sum[:]), nil
	})
	if err != nil {
		return Manifest{}, err
	}
	manifest.Digest = digest
	return manifest, nil
}

// isLegacyVersionID reports an archive built before ids were content digests:
// its id is RefID(name, image_version) and says nothing about its content.
func isLegacyVersionID(manifest Manifest) bool {
	return manifest.ImageVersion != "" && manifest.ID == RefID(manifest.Name, manifest.ImageVersion)
}

// archiveDigest decides the digest of an archive by its manifest id:
//
//   - no id (schema v1 and old unversioned v2): the sha256 of the archive file;
//   - id == RefID(name, image_version): the legacy id, as built;
//   - any other id: the content digest, which must equal the id.
//
// members and fileDigest are called only for the class that needs them.
func archiveDigest(manifest Manifest, members func() (map[string]portableImageMember, error), fileDigest func() (string, error)) (string, error) {
	switch {
	case manifest.ID == "":
		return fileDigest()
	case isLegacyVersionID(manifest):
		return manifest.ID, nil
	}
	parsed, err := members()
	if err != nil {
		return "", err
	}
	digest, err := contentDigest(parsed)
	if err != nil {
		return "", err
	}
	if digest != manifest.ID {
		return "", errors.New("image manifest id does not match content digest")
	}
	return digest, nil
}

func ValidatePortableArchive(archive []byte, ref Ref) (Manifest, error) {
	manifest, _, err := validatePortableArchive(archive, ref)
	return manifest, err
}

// ValidatePortableArchiveContract additionally checks daemon/capability
// compatibility before an archive may be imported on a destination.
func ValidatePortableArchiveContract(archive []byte, ref Ref, resolver imagecontract.ExternalResolver) (Manifest, error) {
	manifest, _, err := validatePortableArchiveContract(archive, ref, resolver, true)
	return manifest, err
}

func validateV2PortableMembers(manifestBody []byte, members map[string]portableImageMember, ref Ref, manifest *Manifest, resolver imagecontract.ExternalResolver, enforceContract bool) error {
	var strict v2PortableManifest
	if err := decodeStrictMember(manifestBody, &strict); err != nil {
		return fmt.Errorf("invalid schema-v2 manifest: %w", err)
	}
	if err := validateV2ManifestFields(strict, ref, manifestBody); err != nil {
		return err
	}
	template, err := readV2PortableTemplate(members, strict.PromptTemplateSHA256)
	if err != nil {
		return err
	}
	want := map[string]bool{"manifest.json": true, "prompt/template.json": true}
	if err := checkV2PromptLayers(template, members, want); err != nil {
		return err
	}
	if err := checkV2PortableSkills(strict.Skills, members, want); err != nil {
		return err
	}
	for name := range members {
		if !want[name] {
			return fmt.Errorf("unexpected schema-v2 image member %q", name)
		}
	}
	manifest.Capabilities = make([]ManifestCapability, 0, len(strict.Capabilities))
	manifest.ImageVersion = strict.ImageVersion
	for _, capability := range strict.Capabilities {
		manifest.Capabilities = append(manifest.Capabilities, ManifestCapability{Name: capability.Name})
	}
	manifest.Skills = append([]imagekit.SkillMetadata(nil), strict.Skills...)
	if manifest.Skills == nil {
		manifest.Skills = []imagekit.SkillMetadata{}
	}
	if enforceContract {
		return validateManifestContract(*manifest, template, func(skill imagekit.SkillMetadata, launcher string) bool {
			member, ok := members[skill.ArchiveRoot+"/"+launcher]
			return ok && member.mode&0o111 != 0
		}, resolver)
	}
	return nil
}

// validateV2ManifestFields checks the fields of a schema-v2 manifest that need
// no other archive member.
func validateV2ManifestFields(strict v2PortableManifest, ref Ref, manifestBody []byte) error {
	if strict.SchemaVersion != 2 || strict.Name != ref.Name || strict.PromptTemplateSHA256 == "" {
		return errors.New("invalid schema-v2 manifest identity")
	}
	if strict.ImageVersion != "" {
		if err := imagefile.ValidateImageVersion(strict.ImageVersion); err != nil {
			return err
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, strict.BuiltAt); err != nil {
		return errors.New("invalid schema-v2 manifest built_at")
	}
	if err := validatePortableRole(strict.Role, manifestBody); err != nil {
		return err
	}
	seenCapabilities := make(map[string]bool, len(strict.Capabilities))
	for _, capability := range strict.Capabilities {
		if !portableCapabilityName.MatchString(capability.Name) || seenCapabilities[capability.Name] {
			return fmt.Errorf("invalid or duplicate schema-v2 capability name %q", capability.Name)
		}
		seenCapabilities[capability.Name] = true
	}
	return nil
}

// readV2PortableTemplate decodes the prompt template member and requires the
// digest the manifest declares for it.
func readV2PortableTemplate(members map[string]portableImageMember, wantSHA256 string) (PromptTemplate, error) {
	templateMember, ok := members["prompt/template.json"]
	if !ok {
		return PromptTemplate{}, errors.New("schema-v2 prompt template is missing")
	}
	if templateMember.mode != 0o600 {
		return PromptTemplate{}, errors.New("schema-v2 prompt template has invalid mode")
	}
	var template PromptTemplate
	if err := decodeStrictMember(templateMember.body, &template); err != nil {
		return PromptTemplate{}, fmt.Errorf("invalid schema-v2 prompt template: %w", err)
	}
	if err := ValidatePromptTemplate(template); err != nil {
		return PromptTemplate{}, err
	}
	if wantSHA256 != template.SHA256 {
		return PromptTemplate{}, errors.New("manifest prompt template digest mismatch")
	}
	return template, nil
}

// checkV2PromptLayers verifies the member of each file entry and marks it in
// want.
func checkV2PromptLayers(template PromptTemplate, members map[string]portableImageMember, want map[string]bool) error {
	var totalPromptBytes int64
	for i, entry := range template.Entries {
		if entry.Kind != "file" {
			continue
		}
		if entry.ArchivePath == "" || !strings.HasPrefix(entry.ArchivePath, "prompt/layers/") {
			return fmt.Errorf("template entry %d has invalid layer path", i)
		}
		member, ok := members[entry.ArchivePath]
		if !ok {
			return fmt.Errorf("template entry %d layer is missing", i)
		}
		if member.mode != 0o600 || int64(len(member.body)) != entry.Size || sha256hex(member.body) != entry.SHA256 {
			return fmt.Errorf("template entry %d layer integrity mismatch", i)
		}
		if totalPromptBytes > maxV2PromptBytes-entry.Size {
			return fmt.Errorf("prompt layers exceed %d aggregate bytes", maxV2PromptBytes)
		}
		totalPromptBytes += entry.Size
		want[entry.ArchivePath] = true
	}
	return nil
}

// checkV2PortableSkills rebuilds each manifest skill from its archive members,
// which it marks in want, and validates the rebuilt set.
func checkV2PortableSkills(skills []imagekit.SkillMetadata, members map[string]portableImageMember, want map[string]bool) error {
	preparedSkills := make([]imagekit.PreparedSkill, 0, len(skills))
	seenSkillRoots := make(map[string]bool, len(skills))
	for i, skill := range skills {
		if skill.Source == "" || !validSkillCategory(skill.Category) || skill.ArchiveRoot != "skills/"+skill.Name || seenSkillRoots[skill.ArchiveRoot] {
			return fmt.Errorf("invalid schema-v2 skill metadata at index %d", i)
		}
		seenSkillRoots[skill.ArchiveRoot] = true
		prepared := imagekit.PreparedSkill{Metadata: skill, Files: portableSkillFiles(skill, members, want)}
		if err := imagekit.ValidateSkill(prepared); err != nil {
			return fmt.Errorf("invalid schema-v2 skill %q: %w", skill.Name, err)
		}
		preparedSkills = append(preparedSkills, prepared)
	}
	return imagekit.ValidateSkills(preparedSkills)
}

// portableSkillFiles collects the members under the skill's archive root,
// sorted by relative path, and marks them in want.
func portableSkillFiles(skill imagekit.SkillMetadata, members map[string]portableImageMember, want map[string]bool) []imagekit.SkillFile {
	prefix := skill.ArchiveRoot + "/"
	files := make([]imagekit.SkillFile, 0, skill.FileCount)
	for name, member := range members {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(name, prefix)
		sum := sha256.Sum256(member.body)
		files = append(files, imagekit.SkillFile{
			RelativePath: rel,
			Size:         int64(len(member.body)),
			SHA256:       hex.EncodeToString(sum[:]),
			Executable:   member.mode == 0o700,
			Body:         member.body,
		})
		want[name] = true
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
	return files
}

// ValidateUnpackedContract checks a staged schema-v2 image before any bridge,
// shim, directory, or database publication occurs.
func ValidateUnpackedContract(manifest Manifest, root string, resolver imagecontract.ExternalResolver) error {
	if manifest.SchemaVersion != 2 {
		return nil
	}
	body, err := os.ReadFile(filepath.Join(root, "prompt", "template.json"))
	if err != nil {
		return err
	}
	var template PromptTemplate
	if err := json.Unmarshal(body, &template); err != nil {
		return err
	}
	if err := ValidatePromptTemplate(template); err != nil {
		return err
	}
	return validateManifestContract(manifest, template, func(skill imagekit.SkillMetadata, launcher string) bool {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(skill.ArchiveRoot), filepath.FromSlash(launcher)))
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
	}, resolver)
}

func validateManifestContract(manifest Manifest, template PromptTemplate, executable func(imagekit.SkillMetadata, string) bool, resolver imagecontract.ExternalResolver) error {
	input := imagecontract.Input{
		Capabilities: make([]string, 0, len(manifest.Capabilities)),
		Skills:       make([]imagecontract.Skill, 0, len(manifest.Skills)),
	}
	for _, capability := range manifest.Capabilities {
		input.Capabilities = append(input.Capabilities, capability.Name)
	}
	for _, entry := range template.Entries {
		if entry.Kind == "runtime" {
			input.Runtimes = append(input.Runtimes, entry.Runtime)
		}
	}
	for _, skill := range manifest.Skills {
		executables := map[string]bool{}
		for _, capability := range manifest.Capabilities {
			metadata, ok := imagecontract.Builtin(capability.Name)
			if ok && metadata.Skill == skill.Name && metadata.Launcher != "" && executable(skill, metadata.Launcher) {
				executables[metadata.Launcher] = true
			}
		}
		input.Skills = append(input.Skills, imagecontract.Skill{Name: skill.Name, Executables: executables})
	}
	return imagecontract.Validate(input, resolver)
}

func validSkillCategory(category string) bool {
	switch category {
	case "current-store", "store", "module", "source", "absolute":
		return true
	default:
		return false
	}
}

// decodeStrictMember decodes one strict JSON archive member, keeping this
// package's "multiple JSON values" text for trailing data.
func decodeStrictMember(body []byte, v any) error {
	err := safefs.DecodeStrictJSON(bytes.NewReader(body), v)
	if errors.Is(err, safefs.ErrTrailingData) {
		return fmt.Errorf("multiple JSON values: %w", err)
	}
	return err
}
