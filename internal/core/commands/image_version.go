package commands

import (
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/imagefile"
)

func imageVersionGet() dispatch.Command {
	return dispatch.Command{
		Path: "image.version.get", Summary: "Print image_version from a local Tariboyfile.yaml",
		Args:    []registry.Arg{{Name: "path", Flag: "path", Type: registry.String, Default: ".", Help: "Tariboyfile.yaml or its directory"}},
		Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) { return imagefile.GetVersion(p.String("path")) },
	}
}

func imageVersionUpdate() dispatch.Command {
	return dispatch.Command{
		Path: "image.version.update", Summary: "Bump image_version in a local Tariboyfile.yaml",
		Args: []registry.Arg{
			{Name: "part", Type: registry.String, Required: true, Help: "SemVer component to increment: major, minor, or patch"},
			{Name: "path", Flag: "path", Type: registry.String, Default: ".", Help: "Tariboyfile.yaml or its directory"},
		},
		Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
			return imagefile.UpdateVersion(p.String("path"), p.String("part"))
		},
	}
}
