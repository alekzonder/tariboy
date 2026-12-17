package workflowarchive

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"

	"github.com/alekzonder/tariboy/internal/refstore"
	"github.com/alekzonder/tariboy/internal/rolefile"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

const (
	maxFiles     = 256
	maxFileSize  = 4 << 20
	maxTotalSize = 32 << 20

	ManifestName = "manifest.json"
)

// Role describes a workflow in its optional ROLE.md file.
type Role = rolefile.Role

// SourceFile is a file read from the source, held in memory until it is
// copied so the digest and the stored bytes cannot differ.
type SourceFile struct {
	FileEntry
	Content []byte
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// CheckName rejects values that could escape the store when joined into a
// path, with this package's error text.
func CheckName(kind, v string) error {
	if refstore.CheckName(v) != nil {
		return invalidf("%s %q is not a valid name", kind, v)
	}
	return nil
}

// readRegular reads a regular file without following a symlink at path, so a
// file swapped after the directory walk cannot pull in outside bytes. The
// type, size, and mode come from the opened descriptor, and the read stops
// one byte past limit.
func readRegular(path string, limit int64) ([]byte, fs.FileMode, error) {
	content, info, err := safefs.ReadRegular(path, limit)
	if err != nil {
		return nil, 0, err
	}
	return content, info.Mode(), nil
}

// readSourceFile is readRegular; tests replace it to simulate a file that
// grew between the walk and the read.
var readSourceFile = readRegular

// scanError keeps this package's texts for the entries and limits safefs
// refuses while scanning a source.
func scanError(err error) error {
	var pathErr *safefs.PathError
	if !errors.As(err, &pathErr) {
		return err
	}
	switch {
	case errors.Is(err, safefs.ErrUnsafeFile):
		return invalidf("%q is not a regular file (symlinks and special files are not allowed)", pathErr.Rel)
	case errors.Is(err, safefs.ErrTooManyFiles):
		return invalidf("source has more than %d files", maxFiles)
	case errors.Is(err, safefs.ErrFileTooLarge):
		return invalidf("file %q is larger than %d bytes", pathErr.Rel, maxFileSize)
	case errors.Is(err, safefs.ErrTotalTooLarge):
		return invalidf("source is larger than %d bytes", maxTotalSize)
	}
	return err
}

// scan reads the whole source directory. It rejects anything but regular
// files and directories, and enforces the source limits.
func scan(root string) ([]SourceFile, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, invalidf("source directory: %v", err)
	}
	var files []SourceFile
	// MaxTotal is an early check on Lstat sizes; total counts the bytes
	// actually read, so a file that grew after the walk is still bounded.
	var total int64
	opts := safefs.WalkOptions{Dirs: true, MaxFiles: maxFiles, MaxFileSize: maxFileSize, MaxTotal: maxTotalSize}
	err = safefs.WalkRegular(root, opts, func(rel string, d fs.DirEntry, _ fs.FileInfo) error {
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == ManifestName {
			return invalidf("%q is reserved for the stored manifest", rel)
		}
		content, mode, err := readSourceFile(filepath.Join(root, filepath.FromSlash(rel)), maxFileSize)
		if err != nil {
			return invalidf("%q: %v", rel, err)
		}
		total += int64(len(content))
		if total > maxTotalSize {
			return invalidf("source is larger than %d bytes", maxTotalSize)
		}
		sum := sha256.Sum256(content)
		files = append(files, SourceFile{
			FileEntry: FileEntry{
				Path:       rel,
				SHA256:     hex.EncodeToString(sum[:]),
				Executable: mode.Perm()&0o111 != 0,
				Size:       int64(len(content)),
			},
			Content: content,
		})
		return nil
	})
	err = scanError(err)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("scan source: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// checkScanned verifies against the scanned entries, not the file system,
// that the manifest file and every file the manifest names were captured, and
// that every script is executable. Validate looked at the file system earlier;
// this closes the gap between the two looks.
func checkScanned(src *workflowfile.File, entries []FileEntry) error {
	byPath := make(map[string]FileEntry, len(entries))
	for _, e := range entries {
		byPath[e.Path] = e
	}
	if _, ok := byPath[workflowfile.DefaultFilename]; !ok {
		return invalidf("%q was not captured from the source", workflowfile.DefaultFilename)
	}
	for _, p := range src.Files() {
		if _, ok := byPath[p]; !ok {
			return invalidf("file %q named by the manifest was not captured from the source", "./"+p)
		}
	}
	var scripts []string
	for _, s := range src.Statuses {
		if s.Watch != nil {
			scripts = append(scripts, s.Watch.Script)
		}
		for _, t := range s.Transitions {
			for _, c := range t.Checks {
				scripts = append(scripts, c.Script)
			}
		}
	}
	for _, script := range scripts {
		p := path.Clean(script)
		if e, ok := byPath[p]; !ok || !e.Executable {
			return invalidf("script %q is not an executable file in the captured source", "./"+p)
		}
	}
	return nil
}

// storeNameErrors reports a name or version that could escape the store when
// joined into a path, under the manifest field that holds it. The manifest
// rules already refuse such values; this is the store's own guard.
func storeNameErrors(src *workflowfile.File) []workflowfile.ValidationError {
	var errs []workflowfile.ValidationError
	if err := CheckName("workflow name", src.Name); err != nil {
		errs = append(errs, workflowfile.ValidationError{Code: "name_invalid", Path: "name", Message: err.Error()})
	}
	if err := CheckName("workflow version", src.WorkflowVersion); err != nil {
		errs = append(errs, workflowfile.ValidationError{Code: "version_invalid", Path: "workflow_version", Message: err.Error()})
	}
	return errs
}

// PrepareSource validates src, reads its whole directory, and reads the role
// from the captured ROLE.md at the source root, if any.
func PrepareSource(src *workflowfile.File) ([]SourceFile, []FileEntry, *Role, error) {
	if errs := workflowfile.Validate(src); len(errs) > 0 {
		return nil, nil, nil, &InvalidError{Errors: errs}
	}
	if errs := storeNameErrors(src); len(errs) > 0 {
		return nil, nil, nil, &InvalidError{Errors: errs}
	}
	files, err := scan(src.Dir)
	if err != nil {
		return nil, nil, nil, err
	}
	entries := make([]FileEntry, len(files))
	var role *Role
	for i, f := range files {
		entries[i] = f.FileEntry
		if f.Path == rolefile.FileName {
			if role, err = rolefile.FromBytes(f.Content); err != nil {
				return nil, nil, nil, invalidf("%v", err)
			}
		}
	}
	if err := checkScanned(src, entries); err != nil {
		return nil, nil, nil, err
	}
	return files, entries, role, nil
}
