package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/source"
	"github.com/alekzonder/tariboy/next/libs/imagekit/stores"
	"github.com/alekzonder/tariboy/next/tbox/internal/textsafe"
)

func init() {
	commands["build"] = runBuild
}

// tagList is a repeatable --tag flag.
type tagList []string

func (t *tagList) String() string     { return strings.Join(*t, ",") }
func (t *tagList) Set(v string) error { *t = append(*t, v); return nil }

// newResolver builds the production source resolver of a tbox home. Tests of
// this package replace it to reach local repositories.
var newResolver = func(home paths.Home) *source.Resolver {
	return &source.Resolver{Home: home, Git: productionGit(), HTTP: productionHTTP()}
}

// openStore returns the image store of the environment's tbox home.
func openStore(env *Env) (imgstore.Store, error) {
	home, err := openHome(env)
	if err != nil {
		return imgstore.Store{}, err
	}
	return imgstore.Store{Dir: home.ImagesDir(), Shared: env.Getenv("TBOX_HOME") == ""}, nil
}

func fail(env *Env, err error) int {
	if findings := diagnostickit.Public(err); len(findings) > 0 {
		for _, d := range findings {
			fmt.Fprintf(env.Stderr, "tbox: %s [%s]\n", d.Message, d.Code)
			if d.File != "" {
				fmt.Fprint(env.Stderr, d.File)
				if d.Line > 0 {
					fmt.Fprintf(env.Stderr, ":%d", d.Line)
				}
				fmt.Fprintln(env.Stderr)
			}
			if d.Field != "" {
				fmt.Fprintln(env.Stderr, "Field:", d.Field)
			}
			if path := d.Details["path"]; path != "" {
				fmt.Fprintln(env.Stderr, "Path:", path)
			}
			if d.Hint != "" {
				fmt.Fprintln(env.Stderr, "Hint:", d.Hint)
			}
		}
	} else {
		fmt.Fprintf(env.Stderr, "tbox: %s\n", textsafe.Line(err.Error(), 2000))
	}
	return 1
}

func newFlags(name string, w io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(w)
	return fs
}

func runBuild(env *Env, args []string) int {
	var path, name string
	var tags tagList
	var update, noCache bool
	pos, err := parseInterleaved(env, "build", args, func(fs *flag.FlagSet) {
		fs.StringVar(&path, "path", "", "directory of the Tariboyfile")
		fs.StringVar(&name, "name", "", "image name (default: the directory name)")
		fs.BoolVar(&update, "update", false, "re-resolve remote entries and rewrite tbox-lock.json")
		fs.BoolVar(&noCache, "no-cache", false, "rebuild all local sources without using cached results")
		fs.Var(&tags, "tag", "tag to publish; repeatable (default: latest)")
	})
	if err != nil {
		return 2
	}
	if len(pos) > 1 || (len(pos) == 1 && path != "") {
		fmt.Fprint(env.Stderr, buildUsage)
		return 2
	}
	home, err := openHome(env)
	if err != nil {
		return fail(env, err)
	}
	opts := build.Options{Name: name, Tags: tags, Update: update, NoCache: noCache}
	opts.Progress = func(p build.Progress) {
		if p.Stage != "" && p.Current == 0 && !p.Finished {
			fmt.Fprintln(env.Stderr, p.Stage)
		}
	}
	var label string
	if len(pos) == 1 {
		label = pos[0]
	} else {
		opts.SourceDir, label = absDir(env, path), ""
	}
	res, err := buildImage(env, home, opts, label)
	if err != nil {
		return fail(env, err)
	}
	printWarnings(env, res.Result)
	printBuild(env, res.Result)
	if res.note != "" {
		fmt.Fprintln(env.Stdout, res.note)
	}
	return 0
}

// absDir makes dir absolute against the working directory; empty means ".".
func absDir(env *Env, dir string) string {
	if dir == "" {
		dir = "."
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Cwd, dir)
	}
	return dir
}

// storeImageDir returns the source directory of the image STORE/IMAGE and the
// root of its Store. The directory is never reached through a symlink. IMAGE
// is the directory name as the Store lists it; when it is not a valid image
// name, name (the --name flag) must give one.
func storeImageDir(reg stores.Registry, arg, name string) (dir, root string, err error) {
	sel, ok := stores.ParseSelector(arg)
	if !ok || sel.Name == "." || sel.Name == ".." {
		return "", "", fmt.Errorf("%q is not STORE/IMAGE", safe(arg))
	}

	s, err := reg.Get(sel.Store)
	if err != nil {
		return "", "", err
	}
	root = reg.Root(s)
	if root == "" {
		return "", "", fmt.Errorf("store %s has no source directory", sel.Store)
	}
	dir = filepath.Join(root, "images", sel.Name)
	if fi, lerr := os.Lstat(filepath.Join(root, "images")); lerr != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("store %s has no image %q", sel.Store, sel.Name)
	}
	if fi, lerr := os.Lstat(dir); lerr != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("store %s has no image %q", sel.Store, sel.Name)
	}
	if name == "" && imgstore.CheckName(sel.Name) != nil {
		return "", "", fmt.Errorf("store image %q is not a valid image name (first character a-z or 0-9, then a-z 0-9 . _ -); build it with tbox build %s --name NAME", safe(sel.Name), safe(arg))
	}
	return dir, root, nil
}

// builtResult is a build result with the note about a moved image name.
type builtResult struct {
	build.Result
	note string
}

// buildImage builds opts, resolving remote entries with the production
// resolver, and records the source directory beside the fingerprint. The note
// is set when the previous build of the same image name came from another
// directory; label names the new source in it, or is empty for the directory.
func buildImage(env *Env, home paths.Home, opts build.Options, label string) (builtResult, error) {
	store, err := openStore(env)
	if err != nil {
		return builtResult{}, err
	}
	if label != "" {
		reg, err := openRegistry(env)
		if err != nil {
			return builtResult{}, err
		}
		unlock, err := reg.Lock(context.Background())
		if err != nil {
			return builtResult{}, err
		}
		defer unlock()
		opts.SourceDir, opts.StoreRoot, err = storeImageDir(reg, label, opts.Name)
		if err != nil {
			return builtResult{}, err
		}
	}
	opts.Store = store
	opts.Now = env.Now
	opts.Resolver = newResolver(home)
	res, err := build.BuildContext(context.Background(), opts)
	if err != nil {
		return builtResult{}, err
	}
	out := builtResult{Result: res}
	dir, rerr := filepath.Abs(opts.SourceDir)
	if rerr != nil {
		return out, nil
	}
	if res.PreviousSource != "" && res.PreviousSource != dir {
		if label == "" {
			label = dir
		}
		out.note = fmt.Sprintf("note: image %s now comes from %s", safe(res.Name), safe(label))
	}
	if !res.Built && res.PreviousSource != dir {
		if err := opts.Store.SetSourceDir(res.Name, dir, res.Digest); err != nil {
			return builtResult{}, err
		}
	}
	return out, nil
}

// printWarnings writes each build warning to stderr.
func printWarnings(env *Env, res build.Result) {
	for _, w := range res.Warnings {
		fmt.Fprintf(env.Stderr, "warning: %s\n", textsafe.Line(w, 2000))
	}
}

func printBuild(env *Env, res build.Result) {
	for _, u := range res.Updates {
		fmt.Fprintf(env.Stdout, "updated %s %s..%s\n", safe(u.Key), safe(shortCommit(u.Old)), safe(shortCommit(u.New)))
	}
	if !res.Built {
		fmt.Fprintf(env.Stdout, "up to date %s %s\n", res.Name, res.Digest)
		return
	}
	for _, tag := range res.Tags {
		fmt.Fprintf(env.Stdout, "built %s:%s %s\n", res.Name, tag, res.Digest)
	}
	for _, tag := range res.Moved {
		fmt.Fprintf(env.Stdout, "moved %s to new content\n", tag)
	}
}

func shortCommit(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func openHome(env *Env) (paths.Home, error) {
	home, err := paths.Resolve(env.Getenv)
	if err != nil {
		return "", err
	}
	return home, paths.EnsureFormat(string(home))
}
