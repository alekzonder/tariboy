package agentdir

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/alekzonder/tariboy/internal/core/agentskills"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/internal/tidy"
)

var (
	bridgeDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	bridgeKeyPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

func (l Layout) ImageBridgeDir(digest, contractVersion, harness string) (string, error) {
	if !bridgeDigestPattern.MatchString(digest) {
		return "", errors.New("invalid image bridge digest")
	}
	if !bridgeKeyPattern.MatchString(contractVersion) {
		return "", errors.New("invalid image bridge contract version")
	}
	if !bridgeKeyPattern.MatchString(harness) {
		return "", errors.New("invalid image bridge harness")
	}
	return filepath.Join(l.ImageBridgesDir(), digest, contractVersion, harness), nil
}

type BridgeFile struct {
	Path string
	Body []byte
	Mode fs.FileMode
}

type BridgePlan struct {
	SkillDestination string
	Files            []BridgeFile
}

type bridgeSkill struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	ClientVersion string `json:"client_version,omitempty"`
	ArchiveRoot   string `json:"archive_root"`
	FileCount     int    `json:"file_count"`
	Size          int64  `json:"size"`
	TreeSHA256    string `json:"tree_sha256"`
}

type bridgeFileRecord struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   uint32 `json:"mode"`
}

type BridgeManifest struct {
	ImageDigest      string                      `json:"image_digest"`
	Harness          string                      `json:"harness"`
	ContractVersion  string                      `json:"contract_version"`
	SkillDestination string                      `json:"skill_destination"`
	Skills           []bridgeSkill               `json:"skills"`
	Files            map[string]bridgeFileRecord `json:"files"`
}

// bridgePath applies safefs.CleanRel with this package's error text.
func bridgePath(name string) (string, error) {
	clean, err := safefs.CleanRel(name)
	if err != nil {
		return "", fmt.Errorf("invalid bridge path %q", name)
	}
	return clean, nil
}

// bridgeWalkError keeps the bridge's error texts for entries safefs refuses.
func bridgeWalkError(err error) error {
	switch {
	case errors.Is(err, safefs.ErrSymlink):
		return errors.New("image bridge contains a symlink")
	case errors.Is(err, safefs.ErrNonRegular):
		return errors.New("image bridge contains a special file")
	}
	return err
}

func bridgeIdentity(finalDir string) (digest, contractVersion, harness string, err error) {
	clean := filepath.Clean(finalDir)
	harness = filepath.Base(clean)
	contractDir := filepath.Dir(clean)
	contractVersion = filepath.Base(contractDir)
	digest = filepath.Base(filepath.Dir(contractDir))
	if !bridgeDigestPattern.MatchString(digest) || !bridgeKeyPattern.MatchString(contractVersion) || !bridgeKeyPattern.MatchString(harness) {
		return "", "", "", errors.New("invalid final image bridge path")
	}
	return digest, contractVersion, harness, nil
}

func expectedBridgeSkills(expected []agentskills.Metadata) []bridgeSkill {
	out := make([]bridgeSkill, 0, len(expected))
	for _, skill := range expected {
		out = append(out, bridgeSkill{
			Name: skill.Name, Description: skill.Description, ArchiveRoot: skill.ArchiveRoot,
			ClientVersion: skill.ClientVersion,
			FileCount:     skill.FileCount, Size: skill.Size, TreeSHA256: skill.TreeSHA256,
		})
	}
	return out
}

func validateBridgePlan(plan BridgePlan) (string, map[string]BridgeFile, error) {
	destination, err := bridgePath(plan.SkillDestination)
	if err != nil {
		return "", nil, err
	}
	generated := make(map[string]BridgeFile, len(plan.Files))
	for _, file := range plan.Files {
		name, err := bridgePath(file.Path)
		if err != nil {
			return "", nil, err
		}
		if name == "bridge-manifest.json" || name == destination || strings.HasPrefix(name, destination+"/") {
			return "", nil, fmt.Errorf("generated bridge file %q overlaps skill destination", name)
		}
		mode := file.Mode.Perm()
		if mode != 0o600 && mode != 0o700 {
			return "", nil, fmt.Errorf("generated bridge file %q has invalid mode %#o", name, mode)
		}
		if _, duplicate := generated[name]; duplicate {
			return "", nil, fmt.Errorf("duplicate generated bridge file %q", name)
		}
		file.Path = name
		file.Mode = mode
		generated[name] = file
	}
	return destination, generated, nil
}

// ErrImageCopyMismatch marks a bridge failure caused by an agent's image copy
// whose skills differ from the manifest it is prepared for. The copy can be
// unpacked again from its archive.
var ErrImageCopyMismatch = errors.New("image copy does not match its manifest")

// copyMismatch keeps the text of err and matches ErrImageCopyMismatch.
type copyMismatch struct{ error }

func (copyMismatch) Is(target error) bool { return target == ErrImageCopyMismatch }

func (e copyMismatch) Unwrap() error { return e.error }

func compareSkillMetadata(prepared agentskills.Prepared, expected agentskills.Metadata) error {
	meta := prepared.Metadata
	if meta.Name != expected.Name || meta.Description != expected.Description || meta.ArchiveRoot != expected.ArchiveRoot || meta.FileCount != expected.FileCount || meta.Size != expected.Size || meta.TreeSHA256 != expected.TreeSHA256 {
		return copyMismatch{fmt.Errorf("skill %q does not match image manifest", expected.Name)}
	}
	return nil
}

func prepareSourceSkills(imageSkillsDir string, expected []agentskills.Metadata) ([]agentskills.Prepared, error) {
	entries, err := os.ReadDir(imageSkillsDir)
	if err != nil {
		return nil, err
	}
	if len(entries) != len(expected) {
		return nil, copyMismatch{errors.New("canonical image skill directory does not match manifest")}
	}
	prepared := make([]agentskills.Prepared, 0, len(expected))
	seen := make(map[string]bool, len(expected))
	for _, skill := range expected {
		if seen[skill.Name] {
			return nil, fmt.Errorf("duplicate image skill %q", skill.Name)
		}
		seen[skill.Name] = true
		dir := filepath.Join(imageSkillsDir, skill.Name)
		got, err := agentskills.Prepare(imagefile.ResolvedDirectory{Path: dir})
		if err != nil {
			return nil, err
		}
		if err := compareSkillMetadata(got, skill); err != nil {
			return nil, err
		}
		prepared = append(prepared, got)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !seen[entry.Name()] {
			return nil, copyMismatch{fmt.Errorf("unexpected canonical image skill member %q", entry.Name())}
		}
	}
	return prepared, nil
}

func writeBridgeFile(root, name string, body []byte, mode fs.FileMode) error {
	name, err := bridgePath(name)
	if err != nil {
		return err
	}
	dir, err := ensureConfinedDir(root, filepath.FromSlash(path.Dir(name)))
	if err != nil {
		return err
	}
	target := filepath.Join(dir, filepath.Base(name))
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("duplicate bridge path %q", name)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.WriteFile(target, body, mode.Perm()); err != nil {
		return err
	}
	return os.Chmod(target, mode.Perm())
}

func fileRecord(body []byte, mode fs.FileMode) bridgeFileRecord {
	sum := sha256.Sum256(body)
	return bridgeFileRecord{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)), Mode: uint32(mode.Perm())}
}

func syncBridgeTree(root string) error {
	return syncBridgeTreeWith(root, func(name string) error {
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		return file.Sync()
	})
}

func syncBridgeTreeWith(root string, syncPath func(string) error) error {
	syncOne := func(name string, dir bool) error {
		err := syncPath(name)
		if dir && errors.Is(err, os.ErrInvalid) {
			return nil
		}
		return err
	}
	if err := syncOne(root, true); err != nil {
		return err
	}
	return safefs.WalkRegular(root, safefs.WalkOptions{Dirs: true}, func(rel string, d fs.DirEntry, _ fs.FileInfo) error {
		return syncOne(filepath.Join(root, filepath.FromSlash(rel)), d.IsDir())
	})
}

// openCodeInstallFiles are the root entries opencode itself writes into each
// config directory, the skills bridge included, when it installs
// @opencode-ai/plugin for a loaded module. Validation of an opencode bridge
// skips them only at the bridge root, so the install no longer forces a
// rebuild, and the next iteration's install wait, every time. Skills,
// generated files and every other entry keep their integrity and mode checks.
var openCodeInstallFiles = map[string]bool{
	"node_modules":      true,
	"package.json":      true,
	"package-lock.json": true,
	"bun.lock":          true,
	".gitignore":        true,
}

func validatePublishedBridge(finalDir string, expected []agentskills.Metadata, plan BridgePlan) error {
	digest, contractVersion, harness, err := bridgeIdentity(finalDir)
	if err != nil {
		return err
	}
	destination, generated, err := validateBridgePlan(plan)
	if err != nil {
		return err
	}
	manifest, err := readBridgeManifest(finalDir)
	if err != nil {
		return err
	}
	if manifest.ImageDigest != digest || manifest.ContractVersion != contractVersion || manifest.Harness != harness || manifest.SkillDestination != destination {
		return errors.New("image bridge manifest identity mismatch")
	}
	if !equalBridgeSkills(manifest.Skills, expectedBridgeSkills(expected)) {
		return errors.New("image bridge skill metadata mismatch")
	}
	for name, generatedFile := range generated {
		if manifest.Files[name] != fileRecord(generatedFile.Body, generatedFile.Mode) {
			return fmt.Errorf("generated bridge file %q metadata mismatch", name)
		}
	}
	skillPrefixes := make([]string, 0, len(expected))
	for _, skill := range expected {
		skillPrefixes = append(skillPrefixes, path.Join(destination, skill.Name)+"/")
	}
	walk := publishedBridgeWalk{
		finalDir: finalDir, generated: generated, skillPrefixes: skillPrefixes,
		records: manifest.Files, seen: make(map[string]bool, len(manifest.Files)),
	}
	if err := walk.run(harness); err != nil {
		return err
	}
	for _, skill := range expected {
		dir := filepath.Join(finalDir, filepath.FromSlash(destination), skill.Name)
		prepared, err := agentskills.Prepare(imagefile.ResolvedDirectory{Path: dir})
		if err != nil {
			return err
		}
		if err := compareSkillMetadata(prepared, skill); err != nil {
			return err
		}
	}
	return nil
}

func readBridgeManifest(finalDir string) (BridgeManifest, error) {
	body, err := os.ReadFile(filepath.Join(finalDir, "bridge-manifest.json"))
	if err != nil {
		return BridgeManifest{}, err
	}
	var manifest BridgeManifest
	if err := safefs.DecodeStrictJSON(bytes.NewReader(body), &manifest); err != nil {
		if errors.Is(err, safefs.ErrTrailingData) {
			return BridgeManifest{}, errors.New("image bridge manifest contains trailing JSON")
		}
		return BridgeManifest{}, err
	}
	return manifest, nil
}

// publishedBridgeWalk checks the entries of a published bridge against its
// manifest and records the verified files in seen.
type publishedBridgeWalk struct {
	finalDir      string
	generated     map[string]BridgeFile
	skillPrefixes []string
	records       map[string]bridgeFileRecord
	seen          map[string]bool
}

// run checks the bridge root and every entry below it, then requires that each
// manifest record was seen.
func (w publishedBridgeWalk) run(harness string) error {
	rootInfo, err := os.Lstat(w.finalDir)
	if err != nil {
		return err
	}
	if rootInfo.IsDir() && rootInfo.Mode().Perm() != 0o700 {
		return errors.New("image bridge directory has invalid mode")
	}
	skip := func(rel string) bool {
		_, isGenerated := w.generated[rel]
		return harness == "opencode" && openCodeInstallFiles[rel] && !isGenerated
	}
	err = safefs.WalkRegular(w.finalDir, safefs.WalkOptions{Dirs: true, Skip: skip}, w.check)
	if err != nil {
		return bridgeWalkError(err)
	}
	if len(w.seen) != len(w.records) {
		return errors.New("image bridge files are missing")
	}
	return nil
}

func (w publishedBridgeWalk) check(rel string, _ fs.DirEntry, info fs.FileInfo) error {
	if info.IsDir() {
		if info.Mode().Perm() != 0o700 {
			return errors.New("image bridge directory has invalid mode")
		}
		return nil
	}
	member := filepath.Join(w.finalDir, filepath.FromSlash(rel))
	if rel == "bridge-manifest.json" {
		return nil
	}
	if !w.allowed(rel) {
		return fmt.Errorf("unexpected image bridge file %q", rel)
	}
	record, ok := w.records[rel]
	if !ok || uint32(info.Mode().Perm()) != record.Mode || info.Size() != record.Size {
		return fmt.Errorf("image bridge file %q metadata mismatch", rel)
	}
	data, err := os.ReadFile(member)
	if err != nil {
		return err
	}
	if fileRecord(data, info.Mode()).SHA256 != record.SHA256 {
		return fmt.Errorf("image bridge file %q integrity mismatch", rel)
	}
	w.seen[rel] = true
	return nil
}

// allowed reports whether rel is a generated file or lies under a skill.
func (w publishedBridgeWalk) allowed(rel string) bool {
	if _, ok := w.generated[rel]; ok {
		return true
	}
	for _, prefix := range w.skillPrefixes {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

func equalBridgeSkills(a, b []bridgeSkill) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func buildBridgeStage(stage, digest, contractVersion, harness string, expected []agentskills.Metadata, prepared []agentskills.Prepared, plan BridgePlan) error {
	destination, generated, err := validateBridgePlan(plan)
	if err != nil {
		return err
	}
	records := make(map[string]bridgeFileRecord)
	for _, skill := range prepared {
		for _, file := range skill.Files {
			name := path.Join(destination, skill.Metadata.Name, file.RelativePath)
			mode := fs.FileMode(0o600)
			if file.Executable {
				mode = 0o700
			}
			if err := writeBridgeFile(stage, name, file.Body, mode); err != nil {
				return err
			}
			records[name] = fileRecord(file.Body, mode)
		}
	}
	generatedNames := make([]string, 0, len(generated))
	for name := range generated {
		generatedNames = append(generatedNames, name)
	}
	sort.Strings(generatedNames)
	for _, name := range generatedNames {
		file := generated[name]
		if err := writeBridgeFile(stage, name, file.Body, file.Mode); err != nil {
			return err
		}
		records[name] = fileRecord(file.Body, file.Mode)
	}
	manifest := BridgeManifest{
		ImageDigest: digest, Harness: harness, ContractVersion: contractVersion,
		SkillDestination: destination, Skills: expectedBridgeSkills(expected), Files: records,
	}
	manifestBody, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	manifestBody = append(manifestBody, '\n')
	if err := writeBridgeFile(stage, "bridge-manifest.json", manifestBody, 0o600); err != nil {
		return err
	}
	return syncBridgeTree(stage)
}

// PrepareImageBridge publishes the skill bridge for one image at finalDir, or
// keeps the one already published there when it validates. Calls for the same
// finalDir run one at a time within this process. An invalid published bridge
// is moved aside with one rename and replaced by a freshly staged one.
func PrepareImageBridge(imageSkillsDir, finalDir string, expected []agentskills.Metadata, plan BridgePlan) error {
	digest, contractVersion, harness, err := bridgeIdentity(finalDir)
	if err != nil {
		return err
	}
	if len(expected) == 0 {
		return errors.New("cannot prepare an image bridge without skills")
	}
	defer lockBridgeDir(filepath.Clean(finalDir))()
	if err := validatePublishedBridge(finalDir, expected, plan); err == nil {
		return nil
	}
	prepared, err := prepareSourceSkills(imageSkillsDir, expected)
	if err != nil {
		return err
	}
	parent := filepath.Dir(finalDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, "."+harness+"-bridge-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0o700); err != nil {
		return err
	}
	if err := buildBridgeStage(stage, digest, contractVersion, harness, expected, prepared, plan); err != nil {
		return err
	}
	backup := ""
	if _, err := os.Lstat(finalDir); err == nil {
		if backup, err = moveAsideInvalidBridge(parent, harness, finalDir); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := renameBridge(stage, finalDir); err != nil {
		if backup != "" {
			if restoreErr := renameBridge(backup, finalDir); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore previous bridge %s to %s: %w", backup, finalDir, restoreErr))
			}
		}
		return err
	}
	if backup != "" {
		tidy.RemoveAll(nil, backup)
	}
	return validatePublishedBridge(finalDir, expected, plan)
}

// moveAsideInvalidBridge renames finalDir to a fresh .<harness>-invalid-<random>
// name in parent. Rename fails when that name is already taken, and the move is
// then retried under another name.
func moveAsideInvalidBridge(parent, harness, finalDir string) (string, error) {
	const attempts = 10
	for i := 0; ; i++ {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", err
		}
		backup := filepath.Join(parent, "."+harness+"-invalid-"+hex.EncodeToString(random[:]))
		err := renameBridge(finalDir, backup)
		if err == nil {
			return backup, nil
		}
		if _, statErr := os.Lstat(backup); statErr != nil || i == attempts-1 {
			return "", err
		}
	}
}

// renameBridge is os.Rename; tests replace it to count renames.
var renameBridge = os.Rename

// bridgeLocks serializes PrepareImageBridge per final directory. An entry is
// dropped when its last user releases it.
var bridgeLocks = struct {
	mu   sync.Mutex
	dirs map[string]*bridgeLock
}{dirs: map[string]*bridgeLock{}}

type bridgeLock struct {
	mu    sync.Mutex
	users int
}

func lockBridgeDir(dir string) (unlock func()) {
	bridgeLocks.mu.Lock()
	l := bridgeLocks.dirs[dir]
	if l == nil {
		l = &bridgeLock{}
		bridgeLocks.dirs[dir] = l
	}
	l.users++
	bridgeLocks.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		bridgeLocks.mu.Lock()
		if l.users--; l.users == 0 {
			delete(bridgeLocks.dirs, dir)
		}
		bridgeLocks.mu.Unlock()
	}
}
