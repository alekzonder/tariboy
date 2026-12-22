// Package archive assembles and validates the role files carried by OCI images.
package archive

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

const (
	manifestName = "manifest.json"
	templateName = "prompt/template.json"
	layersPrefix = "prompt/layers/"
	skillsPrefix = "skills/"

	// timeLayout is the built_at format of internal/store TimeLayout.
	timeLayout = "2006-01-02T15:04:05.000000000Z"

	maxPromptBytes           = int64(32 << 20)
	maxPromptTemplateEntries = 1024

	modeFile       = int64(0o600)
	modeExecutable = int64(0o700)
)

var archiveBaseCleaner = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Member is one regular file of an archive. Mode is the permission bits,
// 0600 or 0700.
type Member struct {
	Name string
	Mode int64
	Body []byte
}

// TemplateEntry has the JSON of internal/image TemplateEntry.
type TemplateEntry struct {
	Kind        string `json:"kind"`
	Runtime     string `json:"runtime,omitempty"`
	Source      string `json:"source,omitempty"`
	Category    string `json:"category,omitempty"`
	ArchivePath string `json:"archive_path,omitempty"`
	Size        int64  `json:"size,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
}

// Template has the JSON of internal/image PromptTemplate.
type Template struct {
	SchemaVersion int             `json:"schema_version"`
	Entries       []TemplateEntry `json:"entries"`
	SHA256        string          `json:"sha256"`
}

// Capability is a manifest capability. Standalone runs ignore capability declarations.
type Capability struct {
	Name string `json:"name"`
}

// Manifest contains only role data. The store supplies identity and publication time.
type Manifest struct {
	SchemaVersion        int              `json:"schema_version"`
	Name                 string           `json:"-"`
	BuiltAt              string           `json:"-"`
	Capabilities         []Capability     `json:"capabilities"`
	Skills               []skill.Metadata `json:"skills"`
	MCP                  []MCPServer      `json:"mcp,omitempty"`
	PromptTemplateSHA256 string           `json:"prompt_template_sha256"`
	Role                 *tfile.Role      `json:"role,omitempty"`
	Digest               string           `json:"-"`
	Tag                  string           `json:"-"`
}

// PromptLayer is one packaged prompt file. Base is the source file's base
// name.
type PromptLayer struct {
	Runtime  string
	Source   string
	Category string
	Base     string
	Body     []byte
}

// Image is an assembled or read archive. Members are in archive order and
// start with manifest.json and prompt/template.json.
type Image struct {
	Manifest Manifest
	Template Template
	Members  []Member
}

// Assemble prepares the normalized role tree before OCI packaging.
func Assemble(name string, builtAt time.Time, skills []skill.Prepared, prompts []PromptLayer, role *tfile.Role, capabilities ...Capability) (Image, error) {
	if name == "" {
		return Image{}, errors.New("image name is required")
	}
	if err := skill.ValidateSet(skills); err != nil {
		return Image{}, err
	}
	entries, layers, err := promptEntries(prompts)
	if err != nil {
		return Image{}, err
	}
	hash, err := TemplateHash(entries)
	if err != nil {
		return Image{}, err
	}
	template := Template{SchemaVersion: 2, Entries: entries, SHA256: hash}
	man := Manifest{
		SchemaVersion: 2,
		Name:          name,
		BuiltAt:       builtAt.UTC().Format(timeLayout),
		Capabilities:  append([]Capability{}, capabilities...),

		PromptTemplateSHA256: hash,
		Role:                 role,
	}
	return AssemblePrepared(man, template, layers, skills)
}

// AssemblePrepared packages the validated inputs of either frontend. The daemon
// supplies the resolved capability list and runtime entries in the template.
func AssemblePrepared(man Manifest, template Template, layers []Member, skills []skill.Prepared) (Image, error) {
	templateJSON, err := json.MarshalIndent(template, "", "  ")
	if err != nil {
		return Image{}, err
	}
	members := []Member{{Name: manifestName, Mode: modeFile}, {Name: templateName, Mode: modeFile, Body: templateJSON}}
	members = append(members, layers...)
	man.Skills = make([]skill.Metadata, 0, len(skills))
	for _, s := range skills {
		man.Skills = append(man.Skills, s.Metadata)
		members = append(members, treeMembers(s.Metadata.ArchiveRoot, s.Files)...)
	}
	if err := sealManifest(&man, members); err != nil {
		return Image{}, err
	}
	return Image{Manifest: man, Template: template, Members: members}, nil
}

func promptEntries(prompts []PromptLayer) ([]TemplateEntry, []Member, error) {
	if len(prompts) > maxPromptTemplateEntries {
		return nil, nil, fmt.Errorf("prompts has %d entries, maximum is %d", len(prompts), maxPromptTemplateEntries)
	}
	entries := make([]TemplateEntry, 0, len(prompts))
	layers := make([]Member, 0, len(prompts))
	var total int64
	for i, p := range prompts {
		if p.Runtime != "" {
			entries = append(entries, TemplateEntry{Kind: "runtime", Runtime: p.Runtime})
			continue
		}
		size := int64(len(p.Body))
		if total > maxPromptBytes-size {
			return nil, nil, fmt.Errorf("prompt layers exceed %d aggregate bytes", maxPromptBytes)
		}
		total += size
		path := fmt.Sprintf("%s%03d-%s", layersPrefix, i, archiveBaseCleaner.ReplaceAllString(p.Base, "-"))
		entries = append(entries, TemplateEntry{Kind: "file", Source: p.Source, Category: p.Category, ArchivePath: path, Size: size, SHA256: sha256hex(p.Body)})
		layers = append(layers, Member{Name: path, Mode: modeFile, Body: p.Body})
	}
	return entries, layers, nil
}

func treeMembers(root string, files []skill.File) []Member {
	out := make([]Member, 0, len(files))
	for _, file := range files {
		mode := modeFile
		if file.Executable {
			mode = modeExecutable
		}
		out = append(out, Member{Name: root + "/" + file.RelativePath, Mode: mode, Body: file.Body})
	}
	return out
}

func sealManifest(man *Manifest, members []Member) error {
	var err error
	members[0].Body, err = json.MarshalIndent(man, "", "  ")
	return err
}

// Skill returns the metadata of the named skill and its members, named
// relative to the skill root, in archive order.
func (img Image) Skill(name string) (skill.Metadata, []Member, bool) {
	for _, meta := range img.Manifest.Skills {
		if meta.Name != name {
			continue
		}
		prefix := meta.ArchiveRoot + "/"
		var files []Member
		for _, m := range img.Members {
			if rel, ok := strings.CutPrefix(m.Name, prefix); ok {
				files = append(files, Member{Name: rel, Mode: m.Mode, Body: m.Body})
			}
		}
		return meta, files, true
	}
	return skill.Metadata{}, nil, false
}
