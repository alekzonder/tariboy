package agentskills

import (
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/tbox/imagekit"
)

const (
	MaxSkills          = imagekit.MaxSkills
	MaxFilesPerSkill   = imagekit.MaxFilesPerSkill
	MaxFileBytes       = imagekit.MaxFileBytes
	MaxSkillBytes      = imagekit.MaxSkillBytes
	MaxImageSkillBytes = imagekit.MaxImageSkillBytes
)

type Metadata = imagekit.SkillMetadata
type File = imagekit.SkillFile
type Prepared = imagekit.PreparedSkill

func Prepare(resolved imagefile.ResolvedDirectory) (Prepared, error) {
	return prepareWithHook(resolved, nil)
}
func prepareWithHook(resolved imagefile.ResolvedDirectory, beforeDescend func(string) error) (Prepared, error) {
	return imagekit.PrepareSkill(resolved.Path, resolved.CanonicalPath, resolved.Source, resolved.Category, beforeDescend)
}
func ValidateSet(skills []Prepared) error   { return imagekit.ValidateSkills(skills) }
func ValidatePrepared(skill Prepared) error { return imagekit.ValidateSkill(skill) }
