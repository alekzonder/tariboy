package commands

import (
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func workflowVersionGet() dispatch.Command {
	return dispatch.Command{
		Path: "workflow.version.get", Summary: "Print workflow_version from a local Workflowfile.yaml",
		Args: []registry.Arg{{Name: "path", Flag: "path", Type: registry.String, Default: ".", Help: "Workflowfile.yaml or its directory"}},
		Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
			return imagefile.GetVersionField(p.String("path"), "workflow_version", workflowfile.DefaultFilename)
		},
	}
}

func workflowVersionUpdate() dispatch.Command {
	return dispatch.Command{
		Path: "workflow.version.update", Summary: "Bump workflow_version in a local Workflowfile.yaml",
		Args: []registry.Arg{
			{Name: "part", Type: registry.String, Required: true, Help: "SemVer component to increment: major, minor, or patch"},
			{Name: "path", Flag: "path", Type: registry.String, Default: ".", Help: "Workflowfile.yaml or its directory"},
		},
		Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
			return imagefile.UpdateVersionField(p.String("path"), "workflow_version", workflowfile.DefaultFilename, p.String("part"))
		},
	}
}
