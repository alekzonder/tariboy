package api

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

func library(a *API, r *core.Runtime) error {
	// Offline generation needs method types without an open runtime.
	var l *core.Library
	if r != nil {
		l = r.Library
	}
	return errors.Join(
		bind(a, "core.library.list", "Browse resources and sources", "", "", l.List),
		bind(a, "core.library.inspect", "Review a resource and its files", "", "", l.Inspect),
		bind(a, "core.library.source.add", "Register a resource source", "", "", l.AddSource),
		bind(a, "core.library.source.refresh", "Refresh a registered source", "", "", l.Refresh),
		bind(a, "core.library.source.remove", "Remove a registered source", "", "", l.RemoveSource),
		bind(a, "core.library.save", "Save a resource draft", "", "", l.Save),
		bind(a, "core.library.copy", "Copy a verified resource to a writable Store", "", "", l.Copy),
		bind(a, "core.library.commit", "Commit reviewed changes to a Git Store", "", "", l.Commit),
		bind(a, "core.library.push", "Push a reviewed Git commit", "", "", l.Push),
		bind(a, "core.library.image.fromThread", "Draft a role from selected thread resources", "id", "", l.ImageFromThread),
	)
}

type threadConfigure struct {
	ID          string                 `json:"id"`
	Environment core.EnvironmentChange `json:"environment"`
}

func threadEnvironment(a *API, r *core.Runtime) error {
	return errors.Join(
		bind(a, "core.thread.environment", "Show current thread resources", "id", "", func(ctx context.Context, p core.ThreadID) (core.ThreadEnvironment, error) {
			return r.Threads.Environment(ctx, p.ID)
		}),
		bind(a, "core.thread.configure", "Apply resource changes to a thread", "id", "", func(ctx context.Context, p threadConfigure) (core.ThreadEnvironment, error) {
			return r.Threads.Configure(ctx, p.ID, p.Environment)
		}),
	)
}

var environmentFlag = ck.Flag("environment").Help("JSON resource changes, expected references and exact MCP approvals from thread environment")

func libraryDetails(path string) (desc, suffix, related string, flags []ck.Option) {
	source := ck.Flag("source_id").Help("Source ID from library list")
	kind := ck.Flag("kind").Help("Resource kind")
	name := ck.Flag("name").Help("Resource name")
	resource := ck.Flag("ref").Required().Help("Resource reference from library list as JSON")
	revision := ck.Flag("expected_revision")
	switch path {
	case "library.list":
		return "Search the selected server. No directory is assumed.", " --kind skill", "library.inspect", []ck.Option{source, kind, ck.Flag("query").Help("Search by name, description, source or path"), ck.Flag("cwd").Help("Absolute project directory on the server"), ck.Flag("harness").Help("Select a harness profile"), ck.Flag("cursor").Help("Next page cursor")}
	case "library.inspect":
		return "Pass all four fields from the selected reference.", " --source-id my --kind skill --path skills/review --revision HASH", "library.list", []ck.Option{source.Required(), kind.Required(), ck.Flag("path").Required().Help("Resource path in the source"), ck.Flag("revision").Required().Help("Exact resource revision")}
	case "library.source.add":
		return "Register a server directory, archive, Git checkout or Registry image.", " --kind dir --name team --address /data/sources/team", "library.list", []ck.Option{ck.Flag("kind").Required().Enum("dir", "git", "url", "registry").Help("Source type"), ck.Flag("name").Required().Help("Unique source name"), ck.Flag("address").Required().Help("Directory, URL or image reference"), ck.Flag("branch").Help("Git branch"), ck.Flag("writable").Help("Request write access")}
	case "library.source.refresh":
		return "Check for updates without discarding local work.", " --source-id ID", "library.list", []ck.Option{source.Required()}
	case "library.source.remove":
		return "Confirm removal of a registration and its managed checkout.", " --source-id ID --confirmed", "library.list", []ck.Option{source.Required(), ck.Flag("confirmed").Required().Help("Confirm removal")}
	case "library.save":
		return "Create a resource or supply its path and expected revision to edit it.", " --source-id my --kind image-source --name demo --files '[{\"path\":\"Tariboyfile.yaml\",\"content\":\"schema_version: 4\"}]'", "library.inspect", []ck.Option{source.Required(), kind.Required(), name.Required(), ck.Flag("files").Required().Help("Resource files as JSON"), ck.Flag("path").Help("Existing resource path"), revision.Help("Existing resource revision"), ck.Flag("exclusions").Help("Draft exclusions for review only")}
	case "library.copy":
		return "Create a separate copy without replacing existing files.", " --ref REF --target-id my", "library.list", []ck.Option{resource, ck.Flag("target_id").Required().Help("Destination source ID"), name}
	case "library.commit":
		return "Select repository-relative paths from library inspect. Push separately.", " --ref REF --paths skills/review/SKILL.md --message Review --expected-revision HEAD", "library.inspect", []ck.Option{resource, ck.Flag("paths").Required().Help("Selected Git paths"), ck.Flag("message").Required().Help("Commit message"), revision.Required().Help("Reviewed Git HEAD")}
	case "library.push":
		return "Publish one local commit to its reviewed upstream branch.", " --source-id ID --branch main --commit HASH --expected-head HEAD", "library.commit", []ck.Option{source.Required(), ck.Flag("branch").Required().Help("Target branch"), ck.Flag("commit").Required().Help("Local commit"), ck.Flag("expected_head").Required().Help("Reviewed upstream commit")}
	case "library.image.from-thread":
		return "Review files and exclusions before saving the role.", " --name demo", "thread.environment", []ck.Option{name.Required(), ck.Flag("instructions").Help("Portable role instructions"), ck.Flag("resources").Help("Explicit JSON references from thread environment")}
	case "thread.configure":
		return "Review the revision and MCP commands before applying changes.", ` --environment '{"revision":"REV","add":[]}'`, "thread.environment", []ck.Option{environmentFlag.Required()}
	default:
		return "Read included, native and added resources before configuring a thread.", "", "thread.configure", nil
	}
}
