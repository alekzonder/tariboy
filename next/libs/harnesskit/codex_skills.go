package harnesskit

import (
	"context"
	"errors"
	"path/filepath"
)

const codexSetSkillRoots = "skills/extraRoots/set"

func (s *Session) configureCodexSkills(ctx context.Context, c Config) error {
	skills := c.Skills
	if len(skills.SkillNames) == 0 {
		return nil
	}
	_, err := s.call(ctx, codexSetSkillRoots, object{"extraRoots": []string{skills.ImageSkillsDir}})
	if !errors.Is(err, ErrUnsupported) {
		var result object
		if err == nil {
			result, err = s.call(ctx, "skills/list", object{"cwds": []string{c.CWD}, "forceReload": true})
		}
		if err != nil && !errors.Is(err, ErrRejected) {
			return err
		}
		if skills.codexSkillsListed(result, c.CWD) {
			return nil
		}
		// An internal error can leave roots installed even when registration failed.
		if _, err := s.call(ctx, codexSetSkillRoots, object{"extraRoots": []string{}}); err != nil {
			return err
		}
	}
	if skills.RequireNative {
		return ErrUnsupported
	}
	s.skillPrefix = skills.PromptPrefix
	return nil
}

func (skills SkillLaunchConfig) codexSkillsListed(result object, cwd string) bool {
	data := list(result, "data")
	if len(data) != 1 || !sameDirectory(cwd, str(data[0], "cwd")) {
		return false
	}
	expected := make(map[string]string, len(skills.SkillNames))
	for _, name := range skills.SkillNames {
		expected[name] = filepath.Join(skills.ImageSkillsDir, name, "SKILL.md")
	}
	for _, skill := range list(data[0], "skills") {
		name := str(skill, "name")
		if skill["enabled"] == true && expected[name] == str(skill, "path") {
			delete(expected, name)
		}
	}
	return len(expected) == 0
}
