// Package imagekit exposes the image engine shared by tbox and Tariboy.
package imagekit

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/lock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skillslock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/source"
)

func SkillHash(dir string) (string, error) { return skillslock.Hash(dir) }

// Skills shares one mirror refresh per repository across the build's layers.
type Skills struct{ resolver source.Resolver }

func NewSkills(home string) Skills {
	return Skills{resolver: source.Resolver{Home: paths.Home(home)}.WithSession()}
}

// Restore materializes the same locked sources tbox resolves in place. The
// destination is a private build directory, never the source checkout.
func (s Skills) Restore(ctx context.Context, root, dir, dest string, out io.Writer) error {
	locked, err := skillslock.Read(filepath.Join(dir, skillslock.Filename))
	if err != nil || locked == nil {
		return err
	}
	fmt.Fprintf(out, "restore skills-lock.json in %s\n", dir)
	if err := ctx.Err(); err != nil {
		return err
	}
	pins, err := lock.Read(lock.PathFor(dir, s.resolver.Home))
	if err != nil {
		return err
	}
	got, err := skillslock.RestoreWithin(ctx, &s.resolver, dir, root, locked, pins.Pin)
	if err != nil {
		return err
	}
	for _, warning := range got.Warnings {
		fmt.Fprintln(out, warning)
	}
	for name, path := range got.Dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		prepared, err := skill.Prepare(path, path, "source")
		if err != nil {
			return fmt.Errorf("skill %s: %w", name, err)
		}
		target := filepath.Join(dest, ".agents", "skills", name)
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		for _, file := range prepared.Files {
			dst := filepath.Join(target, file.RelativePath)
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			mode := os.FileMode(0600)
			if file.Executable {
				mode = 0700
			}
			if err := os.WriteFile(dst, file.Body, mode); err != nil {
				return err
			}
		}
	}
	return nil
}

const (
	MaxSkills          = skill.MaxSkills
	MaxFilesPerSkill   = skill.MaxFilesPerSkill
	MaxFileBytes       = skill.MaxFileBytes
	MaxSkillBytes      = skill.MaxSkillBytes
	MaxImageSkillBytes = skill.MaxImageSkillBytes
)

type SkillMetadata = skill.Metadata
type SkillFile = skill.File
type PreparedSkill = skill.Prepared

func PrepareSkill(dir, expected, source, category string, beforeOpen func(string) error) (PreparedSkill, error) {
	return skill.PreparePinned(dir, expected, source, category, beforeOpen)
}
func ValidateSkills(skills []PreparedSkill) error { return skill.ValidateSet(skills) }
func ValidateSkill(s PreparedSkill) error         { return skill.ValidatePrepared(s.Metadata, s.Files) }
func ReadSkillFile(path string, info os.FileInfo) ([]byte, os.FileInfo, error) {
	return skill.ReadRegular(path, info)
}
func SkillMeta(body []byte) (string, string, error)   { return skill.ReadMeta(body) }
func ValidSkillName(name string) bool                 { return skill.ValidName(name) }
func SkillTreeHash(files []SkillFile) (string, error) { return skill.TreeHash(files) }
