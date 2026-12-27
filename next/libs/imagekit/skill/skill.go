// Package skill validates and packages Agent Skills for both image builders.
package skill

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	MaxSkills          = 128
	MaxFilesPerSkill   = 1024
	MaxFileBytes       = 8 << 20
	MaxSkillBytes      = 32 << 20
	MaxImageSkillBytes = 128 << 20
)

type Metadata struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	Source        string `json:"source"`
	Category      string `json:"category"`
	ClientVersion string `json:"client_version,omitempty"`
	ArchiveRoot   string `json:"archive_root"`
	FileCount     int    `json:"file_count"`
	Size          int64  `json:"size"`
	TreeSHA256    string `json:"tree_sha256"`
}

type File struct {
	RelativePath string `json:"relative_path"`
	SourcePath   string `json:"-"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	Executable   bool   `json:"executable"`
	Body         []byte `json:"-"`
}

type Prepared struct {
	Metadata Metadata
	Files    []File
}

func isHardlinked(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink > 1
}

// ReadRegular is used by best-effort scope discovery, where only one fixed
// SKILL.md member is inspected. Full image preparation uses descriptor-relative
// traversal below so every path component remains pinned.
func ReadRegular(path string, before os.FileInfo) ([]byte, os.FileInfo, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	if f == nil {
		_ = unix.Close(fd)
		return nil, nil, errors.New("open regular skill file")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) || isHardlinked(opened) {
		return nil, nil, errors.New("skill member changed or is linked")
	}
	body, err := readPinnedRegular(f, opened)
	if err != nil {
		return nil, nil, err
	}
	after, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !snapshotUnchanged(opened, after) {
		return nil, nil, errors.New("skill source changed while reading")
	}
	return body, opened, nil
}

func openSkillMember(parent *os.File, name, displayPath string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), displayPath)
	if f == nil {
		_ = unix.Close(fd)
		return nil, errors.New("open skill member")
	}
	return f, nil
}

func openPinnedSkillRoot(root string) (*os.File, error) {
	clean := filepath.Clean(root)
	if !filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" {
		return nil, errors.New("skill source root must be an absolute Unix path")
	}
	current, err := os.Open(string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	if clean == string(filepath.Separator) {
		return current, nil
	}
	walked := string(filepath.Separator)
	for _, component := range strings.Split(strings.TrimPrefix(clean, string(filepath.Separator)), string(filepath.Separator)) {
		if component == "" || component == "." || component == ".." {
			current.Close()
			return nil, errors.New("invalid skill source component")
		}
		walked = filepath.Join(walked, component)
		fd, openErr := unix.Openat(int(current.Fd()), component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if openErr != nil {
			current.Close()
			return nil, fmt.Errorf("open skill source component %q: %w", walked, openErr)
		}
		next := os.NewFile(uintptr(fd), walked)
		if next == nil {
			_ = unix.Close(fd)
			current.Close()
			return nil, errors.New("open skill source component")
		}
		if closeErr := current.Close(); closeErr != nil {
			next.Close()
			return nil, closeErr
		}
		current = next
	}
	return current, nil
}

func snapshotUnchanged(before, after os.FileInfo) bool {
	return os.SameFile(before, after) &&
		before.Mode() == after.Mode() &&
		before.Size() == after.Size() &&
		before.ModTime().Equal(after.ModTime())
}

func readPinnedRegular(f *os.File, opened os.FileInfo) ([]byte, error) {
	if !opened.Mode().IsRegular() || isHardlinked(opened) {
		return nil, errors.New("skill member changed or is linked")
	}
	if opened.Size() > MaxFileBytes {
		return nil, fmt.Errorf("skill file exceeds %d bytes", MaxFileBytes)
	}
	body, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxFileBytes {
		return nil, fmt.Errorf("skill file exceeds %d bytes", MaxFileBytes)
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !snapshotUnchanged(opened, after) {
		return nil, errors.New("skill source changed while reading")
	}
	return body, nil
}

func verifyCurrentMember(parent *os.File, name, displayPath string, opened os.FileInfo) error {
	current, err := openSkillMember(parent, name, displayPath)
	if err != nil {
		return err
	}
	defer current.Close()
	currentInfo, err := current.Stat()
	if err != nil {
		return err
	}
	if !snapshotUnchanged(opened, currentInfo) {
		return errors.New("skill source changed while reading")
	}
	return nil
}

func walkSkillDirectory(dir *os.File, root, relDir string, skipEvals bool, beforeOpen func(string) error, files *[]File, total *int64) error {
	dirBefore, err := dir.Stat()
	if err != nil {
		return err
	}
	if !dirBefore.IsDir() {
		return errors.New("skill member is not a directory")
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		// Skill evals are authoring evidence, never read during an iteration,
		// so a root-level evals directory stays out of the packaged image.
		if skipEvals && entry.Name() == "evals" && entry.IsDir() {
			continue
		}

		if err := walkSkillEntry(dir, entry, root, relDir, beforeOpen, files, total); err != nil {
			return err
		}
	}
	dirAfter, err := dir.Stat()
	if err != nil {
		return err
	}
	if !snapshotUnchanged(dirBefore, dirAfter) {
		return errors.New("skill directory changed while reading")
	}
	return nil
}

// walkSkillEntry opens one directory entry through its pinned parent, collects
// it, closes it, and verifies by name that the entry is still the same member.
func walkSkillEntry(dir *os.File, entry os.DirEntry, root, relDir string, beforeOpen func(string) error, files *[]File, total *int64) error {
	name := entry.Name()
	if name == "." || name == ".." || strings.ContainsRune(name, filepath.Separator) {
		return fmt.Errorf("invalid skill member name %q", name)
	}
	rel := name
	if relDir != "" {
		rel = filepath.Join(relDir, name)
	}
	relSlash := filepath.ToSlash(rel)
	if beforeOpen != nil {
		if err := beforeOpen(relSlash); err != nil {
			if err == filepath.SkipDir && entry.IsDir() {
				return nil
			}
			return err
		}
	}
	displayPath := filepath.Join(root, rel)
	member, err := openSkillMember(dir, name, displayPath)
	if err != nil {
		return fmt.Errorf("open skill member %q: %w", relSlash, err)
	}
	opened, statErr := member.Stat()
	if statErr != nil {
		member.Close()
		return statErr
	}
	switch {
	case opened.IsDir():
		err = walkSkillDirectory(member, root, rel, false, beforeOpen, files, total)
	case opened.Mode().IsRegular():
		err = collectSkillFile(member, opened, relSlash, displayPath, files, total)
	default:
		err = fmt.Errorf("skill member %q is not a regular file or directory", relSlash)
	}
	closeErr := member.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := verifyCurrentMember(dir, name, displayPath, opened); err != nil {
		return fmt.Errorf("verify skill member %q: %w", relSlash, err)
	}
	return nil
}

// collectSkillFile reads an open regular member and appends it to files. The
// limits are checked here; the caller closes member.
func collectSkillFile(member *os.File, opened os.FileInfo, relSlash, displayPath string, files *[]File, total *int64) error {
	if isHardlinked(opened) {
		return fmt.Errorf("skill member %q is a hardlink", relSlash)
	}
	if len(*files) >= MaxFilesPerSkill {
		return fmt.Errorf("skill has more than %d files", MaxFilesPerSkill)
	}
	body, err := readPinnedRegular(member, opened)
	if err != nil {
		return fmt.Errorf("read skill member %q: %w", relSlash, err)
	}
	if *total > MaxSkillBytes-int64(len(body)) {
		return fmt.Errorf("skill exceeds %d aggregate bytes", MaxSkillBytes)
	}
	*total += int64(len(body))
	sum := sha256.Sum256(body)
	*files = append(*files, File{
		RelativePath: relSlash,
		SourcePath:   displayPath,
		Size:         int64(len(body)),
		SHA256:       hex.EncodeToString(sum[:]),
		Executable:   opened.Mode().Perm()&0o100 != 0,
		Body:         body,
	})
	return nil
}

func TreeHash(files []File) (string, error) {
	h := sha256.New()
	for _, file := range files {
		name := filepath.ToSlash(file.RelativePath)
		if err := binary.Write(h, binary.BigEndian, uint32(len(name))); err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, name)
		mode := uint32(0o600)
		if file.Executable {
			mode = 0o700
		}
		if err := binary.Write(h, binary.BigEndian, mode); err != nil {
			return "", err
		}
		if err := binary.Write(h, binary.BigEndian, uint64(file.Size)); err != nil {
			return "", err
		}
		digest, err := hex.DecodeString(file.SHA256)
		if err != nil {
			return "", err
		}
		_, _ = h.Write(digest)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func Prepare(dir, source, category string) (Prepared, error) {
	return PreparePinned(dir, "", source, category, nil)
}

// PreparePinned checks the root against the path recorded during resolution.
func PreparePinned(dir, expected, source, category string, beforeDescend func(string) error) (Prepared, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return Prepared{}, err
	}
	if _, err := os.Lstat(root); err != nil {
		return Prepared{}, err
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Prepared{}, err
	}
	if expected != "" && canonicalRoot != expected {
		return Prepared{}, errors.New("skill source root changed while resolving")
	}
	root = canonicalRoot
	files, total, err := readTree(root, true, beforeDescend)
	if err != nil {
		return Prepared{}, err
	}
	var skillBody []byte
	for _, file := range files {
		if file.RelativePath == "SKILL.md" {
			skillBody = file.Body
			break
		}
	}
	if skillBody == nil {
		return Prepared{}, errors.New("skill source must contain regular SKILL.md")
	}
	front, err := parseFrontmatter(skillBody)
	if err != nil {
		return Prepared{}, err
	}
	if filepath.Base(root) != front.Name {
		return Prepared{}, fmt.Errorf("skill name %q must match source directory basename %q", front.Name, filepath.Base(root))
	}
	hash, err := TreeHash(files)
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{
		Metadata: Metadata{
			Name:        front.Name,
			Description: front.Description,
			Source:      source,
			Category:    category,
			ArchiveRoot: "skills/" + front.Name,
			FileCount:   len(files),
			Size:        total,
			TreeSHA256:  hash,
		},
		Files: files,
	}, nil
}

func ValidateSet(skills []Prepared) error {
	if len(skills) > MaxSkills {
		return fmt.Errorf("skills has %d entries, maximum is %d", len(skills), MaxSkills)
	}
	seen := make(map[string]bool, len(skills))
	var total int64
	for i, skill := range skills {
		if skill.Metadata.Name == "" {
			return fmt.Errorf("skills[%d]: name is required", i)
		}
		if seen[skill.Metadata.Name] {
			return fmt.Errorf("skills[%d]: duplicate skill name %q", i, skill.Metadata.Name)
		}
		seen[skill.Metadata.Name] = true
		if skill.Metadata.Size < 0 || total > MaxImageSkillBytes-skill.Metadata.Size {
			return fmt.Errorf("skills exceed %d aggregate bytes", MaxImageSkillBytes)
		}
		total += skill.Metadata.Size
	}
	return nil
}

// ReadTree pins each directory without following links and keeps all files,
// including evals, for non-skill image trees. Returning filepath.SkipDir from
// beforeDescend skips a real directory only, without opening it.
func ReadTree(root string, beforeDescend func(string) error) ([]File, int64, error) {
	return readTree(root, false, beforeDescend)
}

func readTree(root string, skipEvals bool, beforeDescend func(string) error) ([]File, int64, error) {
	rootFile, err := openPinnedSkillRoot(root)
	if err != nil {
		return nil, 0, err
	}
	defer rootFile.Close()
	openedRootInfo, err := rootFile.Stat()
	if err != nil {
		return nil, 0, err
	}
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return nil, 0, err
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, 0, errors.New("skill source must be a regular directory")
	}
	if !openedRootInfo.IsDir() || !os.SameFile(rootInfo, openedRootInfo) {
		return nil, 0, errors.New("skill source changed while opening")
	}
	files := make([]File, 0)
	var total int64
	err = walkSkillDirectory(rootFile, root, "", skipEvals, beforeDescend, &files, &total)
	if err != nil {
		return nil, 0, err
	}
	currentRootInfo, err := os.Lstat(root)
	if err != nil || !snapshotUnchanged(openedRootInfo, currentRootInfo) {
		return nil, 0, errors.New("skill source root changed while reading")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
	return files, total, nil
}
