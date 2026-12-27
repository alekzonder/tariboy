// Package build turns a Tariboyfile source directory into a stored image and
// skips the work when the source did not change.
package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/lock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

const fingerprintHeader = "oci-source/4\n"

// racyWindow is how close to the moment of hashing a file's mtime or change
// time may be before the cached hash is not trusted: a write in the same
// clock tick would leave the stat unchanged. Tests lower it, since they
// cannot set an old change time.
var racyWindow = 2 * time.Second

// hashHook, when set, is called with the path of every file body the
// fingerprint reads. Tests count calls to prove a rebuild check does not
// reread unchanged files.
var hashHook func(path string)

// cacheEntry is the stat of a file when it was hashed. An entry of the older
// format has no inode and change time and never matches.
type cacheEntry struct {
	Size     int64  `json:"size"`
	MtimeNS  int64  `json:"mtime_ns"`
	CtimeNS  int64  `json:"ctime_ns"`
	Inode    uint64 `json:"inode"`
	SHA256   string `json:"sha256"`
	HashedAt int64  `json:"hashed_at_ns"`
}

// statCache remembers the content hash of a file by absolute path, size,
// mtime, change time and inode: a same-size edit that restores the mtime
// (cp -p, rsync -t, tar extraction) still changes the change time or the
// inode. A nil cache hashes every file.
type statCache struct {
	old  map[string]cacheEntry
	used map[string]cacheEntry
}

func loadCache(path string) *statCache {
	c := &statCache{old: map[string]cacheEntry{}, used: map[string]cacheEntry{}}
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &c.old) != nil {
			c.old = map[string]cacheEntry{}
		}
	}
	return c
}

// statOf returns the cache key fields of info; ok is false when the
// platform gives no inode and change time.
func statOf(info fs.FileInfo) (cacheEntry, bool) {
	ino, ctime, ok := statID(info)
	return cacheEntry{Size: info.Size(), MtimeNS: info.ModTime().UnixNano(), CtimeNS: ctime, Inode: ino}, ok && ino != 0 && ctime != 0
}

// trusted reports whether e describes the file whose stat is now and was
// hashed long enough after its last change.
func (e cacheEntry) trusted(now cacheEntry) bool {
	if e.Size != now.Size || e.MtimeNS != now.MtimeNS || e.CtimeNS != now.CtimeNS || e.Inode != now.Inode {
		return false
	}
	return e.HashedAt-max(now.MtimeNS, now.CtimeNS) >= int64(racyWindow)
}

// hash returns the SHA-256 of the file body at abs described by info.
func (c *statCache) hash(abs string, info fs.FileInfo) (string, error) {
	now, cacheable := statOf(info)
	if c != nil && cacheable {
		if e, ok := c.old[abs]; ok && e.trusted(now) {
			c.used[abs] = e
			return e.SHA256, nil
		}
	}
	if hashHook != nil {
		hashHook(abs)
	}
	body, err := fsafe.ReadFileNoFollow(abs, skill.MaxFileBytes)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	hexSum := hex.EncodeToString(sum[:])
	if c != nil && cacheable {
		now.SHA256, now.HashedAt = hexSum, time.Now().UnixNano()
		c.used[abs] = now
	}
	return hexSum, nil
}

// save writes the entries used by the last fingerprint. It writes nothing
// when they are the entries it loaded.
func (c *statCache) save(path string) error {
	if c == nil || maps.Equal(c.used, c.old) {
		return nil
	}
	data, err := json.Marshal(c.used)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

// Fingerprint hashes the local inputs of a source stage.
func Fingerprint(f *tfile.File) (string, error) {
	j := job{ctx: context.Background(), f: f}
	if err := j.prepareMCP(); err != nil {
		return "", err
	}
	return j.fingerprint(nil, nil)
}

// StoreInputs fingerprints each confined local stage without building it or
// contacting a registry. A prebuilt dependency must already name immutable content.
func StoreInputs(ctx context.Context, root, dir string) ([]string, error) {
	if root == "" || dir == "" {
		return nil, fmt.Errorf("missing Store root or source directory")
	}
	opts := Options{StoreRoot: root, Tariboy: true, NoCache: true}
	j := job{ctx: ctx, opts: opts}
	layers, err := tfile.ParseLayers(ctx, dir, j.confineLayer)
	if err != nil {
		return nil, err
	}
	if parent := layers[0].From; parent != "" {
		_, digest, ok := strings.Cut(parent, "@")
		if !ok {
			digest = parent
		}
		if !imgstore.ValidDigest(strings.TrimPrefix(digest, "sha256:")) {
			return nil, fmt.Errorf("unpinned image parent")
		}
	}
	var inputs []string
	for _, f := range layers {
		stage := job{ctx: ctx, opts: opts}
		if err := stage.load(f); err != nil {
			return nil, err
		}
		text, err := stage.inputText(nil, nil)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, stage.reviewKey(text))
	}
	return inputs, nil
}

// fpInput is what the text of one entry depends on besides the entry.
type fpInput struct {
	ctx   context.Context
	cache *statCache
	lk    *lock.File
	remap tfile.Remap
	// restored maps the directory of a skill restored from github through
	// skills-lock.json to its lock key.
	restored map[string]string
	prepared *preparedInputs
}

// Cache lookup can use stat hints. Publication always uses the verified
// bytes prepared for this stage, even when a file changes after lookup.
func (j *job) fingerprint(lk *lock.File, prepared *preparedInputs) (string, error) {
	text, err := j.inputText(lk, prepared)
	if err != nil {
		return "", err
	}
	if j.reviewed != "" && j.reviewKey(text) != j.reviewed {
		return "", fmt.Errorf("reviewed image inputs changed")
	}
	header := fmt.Sprintf(fingerprintHeader+"tariboy %t\nparent %s\n", j.opts.Tariboy, j.parent.Manifest.Digest)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(header+text))), nil
}

func (j *job) reviewKey(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d %q\n", j.f.SchemaVersion, j.f.From)+text)))
}

func (j *job) inputText(lk *lock.File, prepared *preparedInputs) (string, error) {
	f := j.f
	in := fpInput{ctx: j.ctx, cache: j.cache, lk: lk, remap: f.Remap, restored: j.restore.restoredKeys(), prepared: prepared}
	var text strings.Builder

	for _, p := range f.Capabilities {
		fmt.Fprintf(&text, "capability %q\n", p.Name)
	}
	for i, s := range f.Skills {
		if err := in.skillText(&text, i, s); err != nil {
			return "", s.Failure(err)
		}
	}
	for _, tree := range j.mcp {
		srv := tree.Server
		fmt.Fprintf(&text, "mcp %q %q %q %s\n", srv.Name, srv.Command, srv.Args, srv.TreeSHA256)
	}
	skillDirs := f.SkillDirs()
	for i, p := range f.Prompts {
		if err := j.ctx.Err(); err != nil {
			return "", err
		}
		if err := in.promptText(&text, i, p, skillDirs); err != nil {
			return "", p.Failure(err)
		}
	}
	var role *tfile.Role
	if prepared != nil {
		role = prepared.role
	} else {
		var err error
		role, err = tfile.RoleRead(f.Dir)
		if err != nil {
			return "", err
		}
	}
	if role == nil {
		text.WriteString("role none\n")
	} else {
		sum := sha256.Sum256([]byte(role.Text))
		fmt.Fprintf(&text, "role %s\n", hex.EncodeToString(sum[:]))
	}
	return text.String(), nil
}

func remoteText(text *strings.Builder, kind, key string, lk *lock.File) error {
	if lk == nil {
		return errUnknown
	}
	e, ok := lk.Entries[key]
	if !ok {
		return errUnknown
	}
	fmt.Fprintf(text, "%s remote %q %s %s\n", kind, key, e.Commit, e.SHA256)
	return nil
}

func (in fpInput) skillText(text *strings.Builder, i int, s tfile.SkillEntry) error {
	if remoteSkill(s) {
		return remoteText(text, "skill", skillKey(s), in.lk)
	}
	abs, source, category, err := tfile.ResolveSkillDirWith(s, in.remap)
	if err != nil {
		return err
	}
	if key, ok := in.restored[abs]; ok {
		fmt.Fprintf(text, "skill %q %s restored\n", source, category)
		return remoteText(text, "skill", key, in.lk)
	}
	var tree string
	if in.prepared != nil {
		tree = in.prepared.skills[i].Metadata.TreeSHA256
	} else {
		tree, err = in.treeHash(abs)
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(text, "skill %q %s %s\n", portable(source), category, tree)
	return nil
}

func (in fpInput) treeHash(abs string) (string, error) {
	var files []skill.File
	err := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if canceled := in.ctx.Err(); canceled != nil {
			return canceled
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(abs, path)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "evals" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("invalid skill member %q", rel)
		}
		if len(files) >= skill.MaxFilesPerSkill {
			return fmt.Errorf("too many files in skill")
		}
		sum, err := in.cache.hash(path, info)
		if err != nil {
			return err
		}
		files = append(files, skill.File{RelativePath: rel, Size: info.Size(), SHA256: sum, Executable: info.Mode().Perm()&0100 != 0})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
	return skill.TreeHash(files)
}

func (in fpInput) promptText(text *strings.Builder, i int, p tfile.PromptEntry, skillDirs []string) error {
	if remotePrompt(p) {
		return remoteText(text, "prompt", promptKey(p), in.lk)
	}
	abs, source, category, err := tfile.ResolvePromptFileWith(p, in.remap, skillDirs...)
	if err != nil {
		return err
	}
	var sum string
	if in.prepared != nil {
		sum = fmt.Sprintf("%x", sha256.Sum256(in.prepared.prompts[i].Body))
	} else {
		info, err := os.Lstat(abs)
		if err != nil {
			return err
		}
		sum, err = in.cache.hash(abs, info)
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(text, "prompt %q %s %s\n", portable(source), category, sum)
	return nil
}
