package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/lock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	srcpkg "github.com/alekzonder/tariboy/next/libs/imagekit/source"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

const maxPromptFile = 4 << 20

// Options configures one build.
type Options struct {
	Progress func(Progress)
	// VerifySource rechecks a reviewed source revision after preparing the tagged image.
	VerifySource func() error
	// ReviewedLayers must match the ordered local inputs returned by StoreInputs.
	ReviewedLayers []string
	// Tariboy keeps capabilities and Tariboy-only
	// entries that standalone schema-v4 builds omit.
	Tariboy   bool
	NoCache   bool
	SourceDir string
	Name      string
	Tags      []string
	Store     imgstore.Store
	Now       func() time.Time
	// Update re-resolves every remote entry and rewrites the lock file.
	Update bool
	// Resolver fetches remote entries; nil makes a remote entry an error.
	Resolver *srcpkg.Resolver
	// StoreRoot is the root of the Store checkout that holds SourceDir, or
	// empty. Its skills-lock.json applies to the source.
	StoreRoot string
}

// Result describes the image a build produced or found up to date.
type Result struct {
	Name           string
	Digest         string
	Tags           []string
	Built          bool
	Moved          []string
	PreviousSource string
	// Updates lists the remote entries whose commit or hash changed.
	Updates []Update
	// Warnings are for the user; the build succeeded despite them.
	Warnings []string
}

func writeAtomic(path string, data []byte) error {
	return imgstore.WriteFileAtomic(path, data)
}

// Build builds the image of opts.SourceDir into the store unless the source
// fingerprint equals the one of the last build and its image is still stored
// under every requested tag. Remote entries are checked against the lock file
// without the network; they are resolved only when a build is needed, when no
// lock record exists, or with opts.Update.
func Build(opts Options) (Result, error) { return BuildContext(context.Background(), opts) }

func run(ctx context.Context, opts Options) (Result, error) {
	if opts.Resolver != nil {
		// One session per build: each git mirror is fetched at most once.
		r := opts.Resolver.WithSession()
		opts.Resolver = &r
	}
	j, err := newJob(ctx, opts)
	if err != nil {
		return Result{}, err
	}
	return j.build()
}

func (j *job) build() (Result, error) {
	defer j.close()
	opts, ctx := j.opts, j.ctx
	if len(j.tags) > 0 {
		for _, w := range j.warnings {
			opts.report(Progress{Warning: w})
		}
	}
	res := Result{Name: j.name, Tags: j.tags, Warnings: j.warnings, Updates: j.updates}
	res.PreviousSource, _ = opts.Store.SourceDir(j.name)
	if !(opts.Update && j.remote) {
		current := j.withRestored(j.lock)
		if done, err := j.upToDate(current, &res); done || err != nil {
			if done && err == nil {
				err = j.writeLock(current)
			}
			return res, err
		}
	}
	var rs *resolution
	var err error
	if j.remote {
		if err := j.stage("Resolving remote sources"); err != nil {
			return Result{}, err
		}
		if rs, err = resolve(ctx, opts.Resolver, j.f, j.lock, opts.Update); err != nil {
			return Result{}, failure(err, "resolve_failed", "Cannot resolve remote source", "Check the remote source, revision and lock file.")
		}
		j.recordRestored(rs)
		res.Updates = append(res.Updates, rs.updates...)
		if done, err := j.upToDate(rs.lock, &res); done || err != nil {
			if done && err == nil {
				err = j.writeLock(rs.lock)
			}
			return res, err
		}
	}
	return j.publish(rs, res)
}

// writeLock stores lk when it differs from the lock file read at the start.
func (j *job) writeLock(lk lock.File) error {
	if j.lockPath == "" || !lockChanged(j.lock, lk) {
		return nil
	}
	return lk.Write(j.lockPath)
}

// job is the state of one Build call.
type job struct {
	reviewed string
	ctx      context.Context
	opts     Options
	dir      string
	name     string
	f        *tfile.File
	tags     []string
	parent   archive.Image
	mcp      []archive.MCPTree
	cache    *statCache
	remote   bool
	lock     lock.File
	lockPath string
	unlock   func()
	restore  *restorer
	warnings []string
	updates  []Update
}

// close releases the lock-file lock.
func (j *job) close() {
	if j.unlock != nil {
		j.unlock()
	}
}

func newJob(ctx context.Context, opts Options) (*job, error) {
	dir, err := filepath.Abs(opts.SourceDir)
	if err != nil {
		return nil, err
	}
	name := opts.Name
	if name == "" {
		name = filepath.Base(dir)
	}
	if err := imgstore.CheckName(name); err != nil {
		return nil, failure(err, "name_invalid", "invalid image name", "Start with a lowercase letter or digit and use lowercase letters, digits, dot, underscore or hyphen.").WithField("name")
	}
	j := &job{ctx: ctx, opts: opts, dir: dir, name: name,
		lock: lock.File{Version: 1, Entries: map[string]lock.Entry{}}}
	if j.tags, err = buildTags(opts.Tags); err != nil {
		return nil, failure(err, "tag_invalid", "Invalid image tag", "Use letters, digits, underscores, dots or hyphens.").WithField("tags")
	}
	if err := j.stage("Validating Tariboyfile.yaml"); err != nil {
		return nil, err
	}
	layers, err := tfile.ParseLayers(ctx, dir, j.confineLayer)
	if err != nil {
		return nil, err
	}
	if opts.ReviewedLayers != nil {
		if len(opts.ReviewedLayers) != len(layers) {
			return nil, errors.New("source layers changed")
		}
		j.reviewed = opts.ReviewedLayers[len(layers)-1]
	}
	if err = j.loadParents(layers); err != nil {
		return nil, err
	}
	if err = j.load(layers[len(layers)-1]); err != nil {
		j.close()
		return nil, err
	}
	return j, nil
}

func (j *job) load(loaded *tfile.File) error {
	if err := loaded.CheckMCPParent(len(j.parent.Manifest.MCP) > 0); err != nil {
		return err
	}
	j.dir = loaded.Dir
	if err := j.prepareRestore(); err != nil {
		return err
	}
	if !j.opts.NoCache {
		j.cache = loadCache(j.opts.Store.StatCachePath(j.name))
	}
	j.f = loaded
	if !j.opts.Tariboy {
		j.f = loaded.ForStandalone()
	}
	j.f.Remap = j.restore.remap()
	if err := checkTariboyOnlyScopes(loaded, j.f); err != nil {
		return err
	}
	if err := j.confineEntries(); err != nil {
		return err
	}
	if err := j.prepareMCP(); err != nil {
		return err
	}
	if len(j.f.Prompts) > 0 {
		if err := j.stage("Loading prompts"); err != nil {
			return err
		}
	}
	if err := j.restore.prime(j.f); err != nil {
		return err
	}
	j.warnings = append(j.warnings, j.sourceWarnings(loaded)...)
	remote := firstRemote(j.f)
	j.remote = remote != nil || len(j.restore.lockEntries()) > 0
	if remote == nil {
		return nil
	}
	if j.opts.Resolver == nil {
		return remote
	}
	return j.openLock()
}

// openLock takes the lock-file lock and reads the lock file. It holds the
// lock from the read to the write so two builds of one source cannot
// overwrite each other's records. A second call does nothing.
func (j *job) openLock() error {
	if j.lockPath != "" {
		return nil
	}
	lockPath := lock.PathFor(j.dir, j.opts.Resolver.Home)
	sum := sha256.Sum256([]byte(lockPath))
	lockFile := filepath.Join(j.opts.Resolver.Home.CacheDir(), "locks", "lockfile-"+hex.EncodeToString(sum[:])+".lock")
	unlock, err := flock.LockContext(j.ctx, lockFile)
	if err != nil {
		return err
	}
	j.unlock = unlock
	if j.lock, err = lock.Read(lockPath); err != nil {
		return err
	}
	j.lockPath = lockPath
	return nil
}

// upToDate computes the fingerprint from lk and reports whether the stored
// image already matches it. An unknown fingerprint is never up to date.
func (j *job) upToDate(lk lock.File, res *Result) (bool, error) {
	if j.opts.NoCache {
		return false, nil
	}
	if err := j.stage("Checking cache"); err != nil {
		return false, err
	}
	fp, err := j.fingerprint(&lk, nil)
	if errors.Is(err, errUnknown) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := j.saveCache(); err != nil {
		return false, err
	}
	digest, ok := upToDate(j.ctx, j.opts.Store, j.name, fp, j.tags)
	if expected := j.opts.Store.ExpectedTagDigest; ok && len(j.tags) > 0 && expected != nil && *expected != digest {
		return false, imgstore.ErrTagChanged
	}
	res.Digest = digest
	return ok, j.ctx.Err()
}

// publish stores the image and fingerprint, then writes the source lock.
func (j *job) publish(rs *resolution, res Result) (Result, error) {
	lk := j.lock
	if rs != nil {
		lk = rs.lock
	}
	inputs, err := j.prepare(rs)
	if err != nil {
		return Result{}, err
	}
	fp, err := j.fingerprint(&lk, &inputs)
	if err != nil {
		return Result{}, err
	}
	img, err := j.inherit(inputs)
	if err != nil {
		return Result{}, err
	}
	if err := j.stage("Publishing image"); err != nil {
		return Result{}, err
	}
	if j.opts.VerifySource != nil && len(j.tags) > 0 {
		if err := j.opts.VerifySource(); err != nil {
			return Result{}, err
		}
	}
	res.Digest, res.Moved, err = j.opts.Store.PublishOCI(j.ctx, img, j.tags, j.dir, fp, j.parent.Manifest.Digest, j.opts.NoCache)
	if err != nil {
		return Result{}, failure(err, "publish_failed", "Cannot publish image", "Check the image store and available space.")
	}
	if rs != nil {
		if err := j.writeLock(rs.lock); err != nil {
			return Result{}, err
		}
	}
	res.Built = true
	return res, nil
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func upToDate(ctx context.Context, store imgstore.Store, name, fp string, tags []string) (string, bool) {
	oldFP, digest, ok := store.Fingerprint(name)
	if !ok || oldFP != fp {
		return "", false
	}
	for _, tag := range tags {
		got, _, err := store.ResolveContext(ctx, imgstore.Ref{Name: name, Tag: tag})
		if err != nil || got != digest {
			return "", false
		}
	}
	return digest, store.Cached(ctx, digest)
}

func buildTags(tags []string) ([]string, error) {
	if len(tags) == 0 {
		tags = []string{"latest"}
	}
	seen := map[string]bool{}
	var out []string
	for _, tag := range tags {
		if err := imgstore.CheckTag(tag); err != nil {
			return nil, err
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out, nil
}

type preparedInputs struct {
	skills  []skill.Prepared
	prompts []archive.PromptLayer
	role    *tfile.Role
}

func (j *job) prepare(rs *resolution) (preparedInputs, error) {
	f := j.f
	if len(f.Skills) > 0 {
		if err := j.stage("Preparing skills"); err != nil {
			return preparedInputs{}, err
		}
	}
	skills := make([]skill.Prepared, 0, len(f.Skills))
	for i, entry := range f.Skills {
		abs, source, category, err := rs.skillDir(entry, f.Remap)
		if err != nil {
			return preparedInputs{}, entry.Failure(err)
		}
		prepared, err := skill.Prepare(abs, portable(source), category)
		if err == nil {
			err = rs.verifySkill(entry, prepared.Metadata.TreeSHA256)
		}
		if err != nil {
			return preparedInputs{}, entry.Failure(fmt.Errorf("skill %s: %w", skillLabel(entry), err))
		}
		skills = append(skills, prepared)
		j.opts.report(Progress{Stage: "Preparing skills", Current: i + 1, Total: len(f.Skills)})
		if err := j.ctx.Err(); err != nil {
			return preparedInputs{}, err
		}
	}
	if err := j.stage("Assembling image"); err != nil {
		return preparedInputs{}, err
	}
	prompts, err := promptLayers(j.ctx, f, rs)
	if err != nil {
		return preparedInputs{}, err
	}
	role, err := tfile.RoleRead(j.dir)
	if err != nil {
		return preparedInputs{}, err
	}
	return preparedInputs{skills, prompts, role}, nil
}

func promptLayers(ctx context.Context, f *tfile.File, rs *resolution) ([]archive.PromptLayer, error) {
	var layers []archive.PromptLayer
	skillDirs := f.SkillDirs()
	for _, entry := range f.Prompts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		abs, source, category, err := rs.promptFile(entry, f.Remap, skillDirs)
		if err != nil {
			return nil, entry.Failure(err)
		}
		body, err := fsafe.ReadFileNoFollow(abs, maxPromptFile)
		if err != nil {
			return nil, entry.Failure(fmt.Errorf("prompt %s: %w", promptLabel(entry), err))
		}
		if err := rs.verifyPrompt(entry, body); err != nil {
			return nil, entry.Failure(fmt.Errorf("prompt %s: %w", promptLabel(entry), err))
		}
		layers = append(layers, archive.PromptLayer{Source: portable(source), Category: category, Base: filepath.Base(abs), Body: body})
	}
	return layers, nil
}

func (j *job) saveCache() error {
	if err := paths.CheckImagesDir(j.opts.Store.Dir); err != nil {
		return failure(err, "access", "Cannot open image store", "Check the images directory and remove any symlink from its path.")
	}
	if err := j.cache.save(j.opts.Store.StatCachePath(j.name)); err != nil {
		return failure(err, "access", "Cannot write image cache", "Check store permissions and available space.")
	}
	return nil
}
