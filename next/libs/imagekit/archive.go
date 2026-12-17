package imagekit

import (
	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

type Member = archive.Member
type Manifest = archive.Manifest
type Template = archive.Template
type TemplateEntry = archive.TemplateEntry
type Capability = archive.Capability
type Role = tfile.Role

func ContentDigest(members []Member) (string, error)       { return archive.ContentDigest(members) }
func TemplateHash(entries []TemplateEntry) (string, error) { return archive.TemplateHash(entries) }
func Assemble(man Manifest, template Template, layers []Member, skills []PreparedSkill) (archive.Image, error) {
	return archive.AssemblePrepared(man, template, layers, skills)
}
