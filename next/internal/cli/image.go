package cli

import (
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

// The CLI expands references before submission. The daemon still requires
// separate name/tags and ref/target fields.
func imageCommands(commands remote.Catalog) {
	build := commands["image build"]
	build.Definition.Description = "Use -t NAME[:TAG] or --name NAME with separate tags. With --detach keep the source directory available until completion."
	build.Definition.Examples = []string{"tariboy image build . -t ghcr.io/team/basic:0.1", "tariboy image build . -n basic -t dev -t latest"}
	for i := range build.Definition.Fields {
		f := &build.Definition.Fields[i]
		switch f.Key {
		case "name":
			f.Required = false
			f.Help = "Repository or a single NAME[:TAG]"
		case "tags":
			f.Help = "NAME[:TAG] or a tag with --name. Repeat for the same repository"
		}
	}
	commands["image build"] = build

	push := commands["image push"]
	push.Definition.Examples = append([]string{"tariboy image push ghcr.io/team/basic:0.1"}, push.Definition.Examples...)
	for i := range push.Definition.Fields {
		f := &push.Definition.Fields[i]
		if f.Key == "target" {
			f.Required = false
			f.Help = "Alternate registry destination with an explicit tag"
		}
	}
	commands["image push"] = push
}

func imageRef(value string) (imgstore.Ref, error) {
	if strings.Contains(value, "://") {
		return imgstore.Ref{}, errors.New("use a repository reference without a URL scheme (omit HTTP or HTTPS)")
	}
	ref, err := imgstore.ParseRef(value)
	if err != nil {
		return imgstore.Ref{}, errors.New("expected a lowercase repository name and optional tag, e.g. ghcr.io/team/basic:0.1")
	}
	return ref, nil
}

func buildArgs(p map[string]any) error {
	name, named := p["name"].(string)
	tags, _ := p["tags"].([]string)
	if named {
		ref, err := imageRef(name)
		if err != nil {
			return err
		}
		if len(tags) == 0 {
			p["name"], p["tags"] = ref.Name, []string{ref.Tag}
			return nil
		}
		if ref.Name != name {
			return errors.New("use an untagged --name with separate --tag values")
		}
		for _, tag := range tags {
			if imgstore.CheckTag(tag) != nil {
				return errors.New("with --name, pass a plain tag or omit --name and use -t NAME:TAG")
			}
		}
		return nil
	}
	if len(tags) == 0 {
		return errors.New("provide -t NAME[:TAG] or --name NAME")
	}
	for i, value := range tags {
		ref, err := imageRef(value)
		if err != nil {
			return err
		}
		if i > 0 && ref.Name != name {
			return errors.New("all -t references must use the same repository")
		}
		name, tags[i] = ref.Name, ref.Tag
	}
	p["name"] = name
	return nil
}

func pushArgs(p map[string]any) error {
	target, ok := p["target"].(string)
	if !ok {
		target, _ = p["ref"].(string)
	}
	ref, err := imageRef(target)
	if err != nil {
		return err
	}
	if ok && ref.Name == target {
		return errors.New("an alternate destination requires an explicit tag")
	}
	if !imgstore.RegistryRef(ref.Name) {
		return errors.New("include a registry host in the reference or supply a separate destination")
	}
	p["target"] = ref.String()
	return nil
}
