package api

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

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

func threadResourceDetails(path string) (desc, suffix, related string, flags []ck.Option) {
	switch path {
	case "thread.configure":
		return "Review the revision and MCP commands before applying changes.", ` --environment '{"revision":"REV","add":[]}'`, "thread.environment", []ck.Option{environmentFlag.Required()}
	default:
		return "Read included, native and added resources before configuring a thread.", "", "thread.configure", nil
	}
}
