package harnesskit

import (
	"context"
	"errors"
	"path/filepath"
)

func (s *Session) configureCodexSkills(ctx context.Context, c Config) error {
	skills := c.Skills
	if len(skills.SkillNames) == 0 {
		return nil
	}
	const set = "skills/extraRoots/set"
	_, err := s.call(ctx, set, object{"extraRoots": []string{skills.ImageSkillsDir}})
	if errors.Is(err, ErrRejected) {
		// Older servers reject the optional method before registering a root.
		s.skillPrefix = skills.PromptPrefix
		return nil
	}
	if err != nil {
		return err
	}
	result, err := s.call(ctx, "skills/list", object{"cwds": []string{c.CWD}, "forceReload": true})
	if err != nil && !errors.Is(err, ErrRejected) {
		return err
	}
	if skills.codexSkillsListed(result, c.CWD) {
		return nil
	}
	// Drop a partially discovered set before using the catalog.
	if _, err := s.call(ctx, set, object{"extraRoots": []string{}}); err != nil {
		return err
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
