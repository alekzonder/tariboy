package build

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

// Build each local stage before taking the next source's lock. Only the
// oldest local stage can name a prebuilt parent.
func (j *job) loadParents(layers []*tfile.File) error {
	if ref := layers[0].From; ref != "" {
		if err := j.stage("Resolving parent image"); err != nil {
			return err
		}
		parent, err := j.opts.Store.OpenReferenceContext(j.ctx, ref)
		if errors.Is(err, imgstore.ErrNotFound) && j.opts.Tariboy && j.opts.StoreRoot == "" && imgstore.RegistryRef(ref) {
			if err := j.stage("Pulling parent image"); err != nil {
				return err
			}
			parent, err = j.opts.Store.Pull(j.ctx, ref)
		}
		if err != nil {
			return failure(err, "parent_invalid", "Cannot open parent image", "Check from and build, pull or import the parent into the shared store.").WithField("from")
		}
		j.parent = parent
	}
	for i, src := range layers[:len(layers)-1] {
		if err := j.stage("Building parent image"); err != nil {
			return err
		}
		stage := job{ctx: j.ctx, opts: j.opts, parent: j.parent, name: fmt.Sprintf("stage-%x", sha256.Sum256([]byte(src.Dir))), lock: j.lock}
		if j.opts.ReviewedLayers != nil {
			stage.reviewed = j.opts.ReviewedLayers[i]
		}
		if err := stage.load(src); err != nil {
			stage.close()
			return err
		}
		res, err := stage.build()
		if err != nil {
			return err
		}
		if !res.Built {
			j.opts.report(Progress{Stage: "Parent image up to date", Cached: true})
		}
		j.warnings = append(j.warnings, res.Warnings...)
		j.updates = append(j.updates, res.Updates...)
		j.parent, err = j.opts.Store.OpenDigest("", res.Digest)
		if err != nil {
			return err
		}
	}
	return nil
}

func portable(source string) string {
	if filepath.IsAbs(source) {
		return filepath.Base(source)
	}
	return source
}

func (j *job) inherit(in preparedInputs) (archive.Image, error) {
	role := in.role
	var capabilities []archive.Capability
	for _, p := range j.f.Capabilities {
		capabilities = append(capabilities, archive.Capability{Name: p.Name})
	}
	parent := j.parent
	if role == nil {
		role = parent.Manifest.Role
	}
	var caps []archive.Capability
	seen := map[string]bool{}
	for _, c := range append(parent.Manifest.Capabilities, capabilities...) {
		if !seen[c.Name] {
			seen[c.Name] = true
			caps = append(caps, c)
		}
	}
	img, err := archive.Assemble(j.name, j.opts.now(), mergedSkills(parent, in.skills), mergedPrompts(parent, in.prompts), role, caps...)
	if err != nil {
		return archive.Image{}, err
	}
	if err := img.AddMCP(parent, j.mcp); err != nil {
		return archive.Image{}, failure(err, "mcp_invalid", "MCP configuration too large", "Use at most 16 servers and 16 KiB of MCP metadata across the image.").WithField("mcp")
	}
	return img, nil
}

func mergedSkills(parent archive.Image, skills []skill.Prepared) []skill.Prepared {
	replaced := map[string]bool{}
	for _, s := range skills {
		replaced[s.Metadata.Name] = true
	}
	var inherited []skill.Prepared
	for _, meta := range parent.Manifest.Skills {
		if replaced[meta.Name] {
			continue
		}
		_, members, _ := parent.Skill(meta.Name)
		s := skill.Prepared{Metadata: meta}
		for _, m := range members {
			s.Files = append(s.Files, skill.File{RelativePath: m.Name, Executable: m.Mode&0100 != 0, Body: m.Body})
		}
		inherited = append(inherited, s)
	}
	return append(inherited, skills...)
}

func mergedPrompts(parent archive.Image, prompts []archive.PromptLayer) []archive.PromptLayer {
	files := map[string][]byte{}
	for _, m := range parent.Members {
		files[m.Name] = m.Body
	}
	var out []archive.PromptLayer
	seen := map[string]bool{}
	for i, e := range parent.Template.Entries {
		seen[e.SHA256] = true
		base := strings.TrimPrefix(filepath.Base(e.ArchivePath), fmt.Sprintf("%03d-", i))
		out = append(out, archive.PromptLayer{Base: base, Source: e.Source, Category: e.Category, Body: files[e.ArchivePath]})
	}
	for _, p := range prompts {
		key := fmt.Sprintf("%x", sha256.Sum256(p.Body))
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	return out
}
