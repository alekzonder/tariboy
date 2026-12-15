package imagefile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/tbox/imagekit"
)

// StageCheck verifies the restored locks before layers inherit Store skills.
type StageCheck interface {
	RecordStage(source, dest string) error
	Verify() error
}

// StageLocks restores skills in a private copy of the selected layers. A
// directory under images/ also sees the Store lock and shared skills.
func StageLocks(ctx context.Context, layers []string, buildRoot, home string, out io.Writer, check StageCheck) (string, func(), error) {
	if len(layers) == 0 {
		return "", nil, errors.New("image layers are required")
	}
	root := layers[len(layers)-1]
	dirs := layers
	if filepath.Base(filepath.Dir(root)) == "images" {
		root = filepath.Dir(filepath.Dir(root))
		dirs = append([]string{root}, layers...)
	} else if len(layers) > 1 {
		// Standalone images can inherit from sibling directories.
		root = filepath.Dir(root)
		for _, layer := range layers {
			if layer == root {
				return "", nil, errors.New("image layer contains its child directory")
			}
		}
	}
	for _, src := range dirs {
		if _, err := os.Lstat(filepath.Join(src, skillsLockFile)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", nil, err
		}
		if err := os.MkdirAll(buildRoot, 0700); err != nil {
			return "", nil, err
		}
		stage, err := os.MkdirTemp(buildRoot, "locked-")
		if err != nil {
			return "", nil, err
		}
		cleanup := func() { os.RemoveAll(stage) }
		build, err := restoreLayers(ctx, imagekit.NewSkills(home), dirs, root, stage, out, check)
		if err != nil {
			cleanup()
			return "", nil, err
		}
		return build, cleanup, nil
	}
	return layers[len(layers)-1], func() {}, nil
}

func restoreLayers(ctx context.Context, engine imagekit.Skills, dirs []string, root, stage string, out io.Writer, check StageCheck) (string, error) {
	var staged []string
	for _, dir := range dirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("layer outside Store: %s", dir)
		}
		dest := filepath.Join(stage, rel)
		if dir != root || len(dirs) == 1 {
			staged = append(staged, dest)
			if err := stageLayer(root, dir, dest); err != nil {
				return "", err
			}
		}
		if check != nil {
			if err := check.RecordStage(dir, dest); err != nil {
				return "", err
			}
		}
		if err := engine.Restore(ctx, root, dir, dest, out); err != nil {
			return "", err
		}
	}
	if check != nil {
		fmt.Fprintln(out, "verify the installed skills against skills-lock.json")
		if err := check.Verify(); err != nil {
			return "", err
		}
	}
	for _, dir := range staged {
		if err := inheritStoreSkills(stage, dir); err != nil {
			return "", err
		}
	}
	return staged[len(staged)-1], nil
}

// A layer can use a Store skill under its own .agents path, as in tbox.
// Only materialize declared skills, and keep the layer's own copy first.
func inheritStoreSkills(stage, dir string) error {
	if stage == dir {
		return nil
	}
	src, err := ParseV2(dir)
	if err != nil {
		return err
	}
	for _, entry := range src.Skills {
		name, ok := strings.CutPrefix(entry.Dir, "./.agents/skills/")
		if !ok || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			continue
		}
		dest := filepath.Join(dir, entry.Dir)
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			continue
		}
		from := filepath.Join(stage, entry.Dir)
		if _, err := os.Stat(from); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := copyLayer(from, dest, nil); err != nil {
			return err
		}
	}
	return nil
}

func stageLayer(root, dir, dest string) error {
	// Ignore only the exact relative aliases made by older skills installers.
	skip := func(rel string) bool {
		if !strings.HasPrefix(rel, ".") {
			return false
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 3 || parts[0] == ".agents" || parts[1] != "skills" {
			return false
		}
		link, err := os.Readlink(filepath.Join(dir, rel))
		return err == nil && link == "../../.agents/skills/"+parts[2]
	}
	if err := copyLayer(dir, dest, skip); err != nil {
		return err
	}
	src, err := ParseV2(dir)
	if err != nil {
		return err
	}
	for _, entry := range src.Skills {
		if !strings.HasPrefix(entry.Dir, "../") {
			continue
		}
		from := filepath.Join(dir, entry.Dir)
		rel, err := filepath.Rel(root, from)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("external skill outside Store: %s", entry.Dir)
		}
		if strings.HasPrefix(filepath.ToSlash(rel), ".agents/skills/") {
			continue
		}
		canonical, err := filepath.EvalSymlinks(from)
		if err != nil {
			return err
		}
		if canonical != from {
			return fmt.Errorf("symlink in external skill path: %s", entry.Dir)
		}
		if err := copyLayer(from, filepath.Join(dest, entry.Dir), nil); err != nil {
			return err
		}
	}
	return nil
}
