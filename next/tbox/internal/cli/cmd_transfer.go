package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

// inCwd resolves a user path against the working directory of env.
func inCwd(env *Env, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(env.Cwd, p)
}

func runExport(env *Env, args []string) int {
	var out string
	var force bool
	pos, err := parseInterleaved(env, "image export", args, func(fs *flag.FlagSet) {
		fs.StringVar(&out, "o", "", "output file (default: NAME-TAG.oci.tar in the current directory)")
		fs.BoolVar(&force, "force", false, "overwrite an existing output file")
	})
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprint(env.Stderr, exportUsage)
		return 2
	}
	ref, err := imgstore.ParseRef(pos[0])
	if err != nil {
		return fail(env, err)
	}
	store, err := openStore(env)
	if err != nil {
		return fail(env, err)
	}
	name := out
	if name == "" {
		name = strings.NewReplacer("/", "-", ":", "-").Replace(ref.String()) + ".oci.tar"
	}
	target := inCwd(env, name)
	if err := writeExport(store, ref, target, force); err != nil {
		return fail(env, err)
	}
	fmt.Fprintf(env.Stdout, "exported %s to %s\n", ref, target)
	return 0
}

func runImport(env *Env, args []string) int {
	var force bool
	pos, err := parseInterleaved(env, "image import", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&force, "force", false, "move a tag that points at other content")
	})
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprint(env.Stderr, importUsage)
		return 2
	}
	file := pos[0]
	store, err := openStore(env)
	if err != nil {
		return fail(env, err)
	}
	f, err := os.Open(inCwd(env, file))
	if err != nil {
		return fail(env, err)
	}
	defer f.Close()
	img, err := store.Import(f, force)
	if err != nil {
		return fail(env, err)
	}
	fmt.Fprintf(env.Stdout, "imported %s:%s %s\n", img.Manifest.Name, img.Manifest.Tag, img.Manifest.Digest)
	return 0
}

// Publish only complete exports, leaving existing destinations intact on failure.
func writeExport(store imgstore.Store, ref imgstore.Ref, target string, force bool) error {
	f, err := os.CreateTemp(filepath.Dir(target), ".export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(store.Export(ref, f), f.Close()); err != nil {
		return err
	}
	if force {
		return os.Rename(f.Name(), target)
	}
	err = os.Link(f.Name(), target)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists (use --force to overwrite)", target)
	}
	return err
}
