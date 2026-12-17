package tfile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxExtendsDepth = 16

// ExtendsPromptDir is reserved for local prompt files in an assembled v2 source.
const ExtendsPromptDir = ".tariboy-extends"

// LayerPromptPath names a layer's local prompt relative to the assembled source.
func LayerPromptPath(layer int, rel string) string {
	return filepath.Join(ExtendsPromptDir, strconv.Itoa(layer), rel)
}

// ErrRemoteUnsupported is returned by the local resolvers for git and url
// entries; the source package fetches those.
var ErrRemoteUnsupported = fmt.Errorf("remote sources are not supported yet")

// Load parses the Tariboyfile in dir and flattens its extends chain. Parents
// come first, the file itself last. Capabilities keep the first declaration,
// skills keep the last one per skill identity, prompts are de-duplicated. The
// result has no Extends; entries keep the BaseDir of their own layer.
func Load(dir string) (*File, error) {
	return LoadWith(dir, nil)
}

// LoadWith is Load with a path remap: prompt de-duplication reads the
// remapped files, and the result carries remap in File.Remap.
func LoadWith(dir string, remap Remap) (*File, error) {
	return LoadContext(context.Background(), dir, remap, nil)
}

// LoadContext reports the start of prompt de-duplication, which reads local files.
func LoadContext(ctx context.Context, dir string, remap Remap, loadingPrompts func()) (*File, error) {
	layers, err := ParseLayers(ctx, dir)
	if err != nil {
		return nil, err
	}
	return MergeLayers(ctx, layers, remap, loadingPrompts)
}

// MergeLayers resolves prompts only after the caller has checked the parsed layers
// and prepared any skill remapping.
func MergeLayers(ctx context.Context, layers []*File, remap Remap, loadingPrompts func()) (*File, error) {
	if len(layers) == 0 {
		return nil, fmt.Errorf("missing image layers")
	}
	merged := &File{}
	layeredV2 := len(layers) > 1 && !slices.ContainsFunc(layers, func(f *File) bool { return f.SchemaVersion != 2 })
	for k, l := range layers {
		if layeredV2 {
			for i, p := range l.Prompts {
				if strings.HasPrefix(p.File, "./") {
					l.Prompts[i].layerSource = "./" + filepath.ToSlash(LayerPromptPath(k, filepath.FromSlash(p.File)))
				}
			}
		}
		merged.Capabilities = append(merged.Capabilities, l.Capabilities...)
		merged.Skills = append(merged.Skills, l.Skills...)
		merged.Prompts = append(merged.Prompts, l.Prompts...)
	}
	root := layers[len(layers)-1]
	merged.Dir = root.Dir
	merged.SchemaVersion = root.SchemaVersion
	merged.ImageVersion = root.ImageVersion
	merged.Remap = remap
	merged.Capabilities = uniqueCapabilities(merged.Capabilities)
	merged.Skills = uniqueSkills(merged.Skills)
	if len(merged.Prompts) > 0 && loadingPrompts != nil {
		loadingPrompts()
	}
	prompts, err := uniquePrompts(ctx, merged.Prompts, remap, merged.SkillDirs())
	if err != nil {
		return nil, err
	}
	merged.Prompts = prompts
	return merged, nil
}

// ParseLayers validates the complete manifest chain, parents first and root last.
func ParseLayers(ctx context.Context, dir string) ([]*File, error) {
	return WalkLayers(dir, func(path string) (*File, []string, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		f, err := Parse(path)
		if err != nil {
			return nil, nil, err
		}
		return f, f.Extends, nil
	})
}

// WalkLayers loads each canonical directory once, parents first in declaration
// order. The caller chooses which source schemas to accept.
func WalkLayers[T any](dir string, load func(string) (T, []string, error)) ([]T, error) {
	var out []T
	seen := map[string]bool{}
	var visit func(dir string, stack []string) error
	visit = func(dir string, stack []string) error {
		canonical, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return fmt.Errorf("extends: image %s is missing: %w", dir, err)
		}
		canonical, err = filepath.Abs(canonical)
		if err != nil {
			return err
		}
		if slices.Contains(stack, canonical) {
			return fmt.Errorf("extends: cycle through %s", canonical)
		}
		if len(stack) >= maxExtendsDepth {
			return fmt.Errorf("extends: chain is deeper than %d images", maxExtendsDepth)
		}
		if seen[canonical] {
			return nil
		}
		f, parents, err := load(canonical)
		if err != nil {
			return fmt.Errorf("extends: %s: %w", canonical, err)
		}
		stack = append(stack, canonical)
		for _, parent := range parents {
			if !filepath.IsAbs(parent) {
				parent = filepath.Join(canonical, parent)
			}
			if err := visit(parent, stack); err != nil {
				return err
			}
		}
		seen[canonical] = true
		out = append(out, f)
		return nil
	}
	if err := visit(dir, nil); err != nil {
		return nil, err
	}
	return out, nil
}

func uniqueCapabilities(capabilities []Capability) []Capability {
	seen := map[string]bool{}
	out := []Capability{}
	for _, p := range capabilities {
		if !seen[p.Name] {
			seen[p.Name] = true
			out = append(out, p)
		}
	}
	return out
}

// skillIdentity is the skill directory name for dir entries, the base name of
// path for git entries and the URL for url entries.
func skillIdentity(s SkillEntry) string {
	switch {
	case s.Dir != "":
		return filepath.Base(filepath.Clean(s.Dir))
	case s.Git != "":
		return filepath.Base(filepath.Clean(s.Path))
	default:
		return s.URL
	}
}

func uniqueSkills(skills []SkillEntry) []SkillEntry {
	last := map[string]int{}
	for i, s := range skills {
		last[skillIdentity(s)] = i
	}
	out := []SkillEntry{}
	for i, s := range skills {
		if last[skillIdentity(s)] == i {
			out = append(out, s)
		}
	}
	return out
}

// promptKey identifies a prompt for de-duplication: a runtime name, a remote
// source, or the SHA-256 of a local file. An entry marked only: tariboy never
// reaches the archive, so it is keyed by its declared location and its file
// is not read. Any other unreadable local file is an error.
func promptKey(p PromptEntry, remap Remap, skillDirs []string) (string, error) {
	switch {
	case p.Runtime != "":
		return "runtime:" + p.Runtime, nil
	case p.Git != "":
		return "git:" + p.Git + "|" + p.Path + "|" + p.Ref, nil
	case p.URL != "":
		return "url:" + p.URL, nil
	case p.Only == onlyTariboy:
		return "path:" + filepath.Join(p.BaseDir, p.File), nil
	}
	path, _, _, err := ResolvePromptFileWith(p, remap, skillDirs...)
	if err != nil {
		return "", fmt.Errorf("prompt %q: %w", p.File, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("prompt %q: %w", p.File, err)
	}
	sum := sha256.Sum256(body)
	return "file:" + hex.EncodeToString(sum[:]), nil
}

func uniquePrompts(ctx context.Context, prompts []PromptEntry, remap Remap, skillDirs []string) ([]PromptEntry, error) {
	seen := map[string]bool{}
	out := []PromptEntry{}
	for _, p := range prompts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, err := promptKey(p, remap, skillDirs)
		if err != nil {
			return nil, p.Failure(err)
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	return out, nil
}
