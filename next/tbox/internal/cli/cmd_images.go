package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"text/tabwriter"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

func init() {
	commands["images"] = runImages
	commands["image"] = runImage
}

const digestPrefix = 12

func short(digest string) string {
	if len(digest) > digestPrefix {
		return digest[:digestPrefix]
	}
	return digest
}

// imageSubcommands are the subcommands of image that parse their own
// arguments; show and rm take a REF and are handled by runImage.
var imageSubcommands = map[string]Command{
	"export": runExport,
	"import": runImport,
	"new":    runImageNew,
}

func runImages(env *Env, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(env.Stderr, "usage: tbox images")
		return 2
	}
	store, err := openStore(env)
	if err != nil {
		return fail(env, err)
	}
	entries, err := store.List()
	if err != nil {
		return fail(env, err)
	}
	rows := storeImageRows(env, entries)
	if len(entries) == 0 && len(rows) == 0 {
		fmt.Fprintln(env.Stdout, "no images")
		return 0
	}
	if len(entries) > 0 {
		tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tTAG\tDIGEST\tBUILT")
		for _, e := range entries {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", safe(e.Name), safe(e.Tag), safe(short(e.Digest)), safe(e.BuiltAt))
		}
		if err := tw.Flush(); err != nil {
			return fail(env, err)
		}
	}
	if len(rows) == 0 {
		return 0
	}
	if len(entries) > 0 {
		fmt.Fprintln(env.Stdout)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STORE/IMAGE\tSTATUS")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\n", r[0], r[1])
	}
	if err := tw.Flush(); err != nil {
		return fail(env, err)
	}
	return 0
}

// Store status indicates whether a local tag exists for this image name.
func storeImageRows(env *Env, built []imgstore.Entry) [][2]string {
	r, err := openRegistry(env)
	if err != nil {
		return nil
	}
	all, err := readInventories(env, r)
	if err != nil {
		fmt.Fprintf(env.Stderr, "warning: %s\n", safe(err.Error()))
		return nil
	}
	have := map[string]bool{}
	for _, e := range built {
		have[e.Name] = true
	}
	var rows [][2]string
	for _, si := range all {
		for _, i := range si.inv.Images {
			label := safe(si.store.Name) + "/" + safe(i.Name)
			switch {
			case i.Err != "" && i.Name == "":
				rows = append(rows, [2]string{safe(si.store.Name), "error: " + safe(i.Err)})
			case i.Err != "":
				rows = append(rows, [2]string{label, "error: " + safe(i.Err)})
			case have[i.Name]:
				rows = append(rows, [2]string{label, "built"})
			default:
				rows = append(rows, [2]string{label, "not built"})
			}
		}
	}
	return rows
}

func runImage(env *Env, args []string) int {
	if len(args) > 0 {
		if sub, ok := imageSubcommands[args[0]]; ok {
			return sub(env, args[1:])
		}
	}
	if len(args) == 0 || (args[0] != "show" && args[0] != "rm") {
		fmt.Fprint(env.Stderr, imageUsage)
		return 2
	}
	pos, err := parseInterleaved(env, "image "+args[0], args[1:], func(*flag.FlagSet) {})
	if err != nil || len(pos) != 1 {
		fmt.Fprint(env.Stderr, imageUsage)
		return 2
	}
	store, err := openStore(env)
	if err != nil {
		return fail(env, err)
	}
	if args[0] == "rm" {
		ref, err := imgstore.ParseRef(pos[0])
		if err != nil {
			return fail(env, err)
		}
		return removeImage(env, store, ref)
	}
	return showImage(env, store, pos[0])
}

func removeImage(env *Env, store imgstore.Store, ref imgstore.Ref) int {
	if err := store.Remove(ref); err != nil {
		if errors.Is(err, imgstore.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return fail(env, fmt.Errorf("image %s not found", ref))
		}
		return fail(env, err)
	}
	fmt.Fprintf(env.Stdout, "removed %s\n", ref)
	return 0
}

func showImage(env *Env, store imgstore.Store, ref string) int {
	img, err := store.OpenReference(ref)
	if err != nil {
		return fail(env, err)
	}
	if img.Manifest.Tag != "" {
		ref = img.Manifest.Name + ":" + img.Manifest.Tag
	}
	printImage(env, ref, img)
	return 0
}

func printImage(env *Env, ref string, img archive.Image) {
	m := img.Manifest
	w := env.Stdout
	fmt.Fprintf(w, "ref: %s\nname: %s\ndigest: %s\n", ref, safe(m.Name), safe(m.Digest))
	fmt.Fprintf(w, "built: %s\nschema: %d\n", safe(m.BuiltAt), m.SchemaVersion)
	if m.Role != nil {
		fmt.Fprintf(w, "role: %s\n", safe(m.Role.Text))
	}
	fmt.Fprintf(w, "skills (%d):\n", len(m.Skills))
	for _, s := range m.Skills {
		fmt.Fprintf(w, "  %s: %s\n", safe(s.Name), safe(s.Description))
	}
	fmt.Fprintf(w, "prompt layers (%d):\n", len(img.Template.Entries))
	for _, e := range img.Template.Entries {
		src := e.Source
		if e.Kind == "runtime" {
			src = "runtime " + e.Runtime
		}
		fmt.Fprintf(w, "  %s (%s)\n", safe(src), safe(e.Category))
	}
}
