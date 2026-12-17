package cli

import (
	"strings"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// RegistryHandlers supplies the operator's image transfers and Compose commands.
type RegistryHandlers struct {
	Push, Pull, Login HandlerFunc
	Compose           func(verb string) HandlerFunc
}

// BuildRegistry binds the offline catalog. Missing handlers are programming errors.
func BuildRegistry(h RegistryHandlers) *Registry {
	r := registry.New[*Ctx]()
	for _, g := range coreGroups() {
		if err := r.RegisterGroup(g.Path, g.Summary); err != nil {
			panic(err)
		}
	}
	for _, c := range coreCommands() {
		h.bind(&c)
		if err := r.Register(c); err != nil {
			panic(err)
		}
	}
	if err := r.Validate(); err != nil {
		panic(err)
	}
	return r
}

func (h RegistryHandlers) bind(c *Command) {
	if c.HTTP != nil {
		c.Handler = requiresHTTP
	}
	if verb, ok := strings.CutPrefix(c.Path, "compose."); ok {
		c.Local = h.Compose(verb)
		return
	}
	switch c.Path {
	case "push":
		c.Handler = h.Push
	case "pull":
		c.Handler = h.Pull
	case "login":
		c.Handler = h.Login
	case "logs":
		c.Follow = followAgentLogs
	case "cp":
		c.Handler = copyFile
	case "secret.set":
		c.Handler = secretSet
	case "daemon.start", "daemon.stop", "daemon.restart", "daemon.logs":
		c.Local = daemonLifecycle(strings.TrimPrefix(c.Path, "daemon."))
	case "daemon.status":
		c.Local = daemonStatusLocal
		c.ExitCodeFrom = stoppedExitCode
	case "image.build":
		c.Local = buildLocal(c.HTTP.Path)
	case "image.validate":
		c.ExitCodeFrom = invalidExitCode
	case "operation.ls":
		c.Local = operationLsLocal
	case "operation.log":
		c.Local = operationLogLocal
	case "update":
		c.Local = updateLocal
	case "version":
		c.Handler = func(c *Ctx, _ registry.Request) (any, error) {
			return c.Version, nil
		}
	case "image.version.get":
		c.Handler = func(_ *Ctx, p registry.Request) (any, error) { return imagefile.GetVersion(p.String("path")) }
	case "image.version.update":
		c.Handler = func(_ *Ctx, p registry.Request) (any, error) {
			return imagefile.UpdateVersion(p.String("path"), p.String("part"))
		}
	case "workflow.version.get":
		c.Handler = func(_ *Ctx, p registry.Request) (any, error) {
			return imagefile.GetVersionField(p.String("path"), "workflow_version", workflowfile.DefaultFilename)
		}
	case "workflow.version.update":
		c.Handler = func(_ *Ctx, p registry.Request) (any, error) {
			return imagefile.UpdateVersionField(p.String("path"), "workflow_version", workflowfile.DefaultFilename, p.String("part"))
		}
	}
}
