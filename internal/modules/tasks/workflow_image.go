package tasksmodule

import (
	"context"
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// BindWorkflowImages binds the minted client once, before the module serves.
func (m *Module) BindWorkflowImages(ctx context.Context, core *modkit.Client) {
	m.workflowCtx, m.workflowCancel = context.WithCancel(ctx)
	m.workflowCore = core
}

// StopWorkflowImages closes admission before waiting for shared database users.
func (m *Module) StopWorkflowImages() {
	m.workflowMu.Lock()
	if m.workflowCancel != nil {
		m.workflowCancel()
	}
	m.workflowMu.Unlock()
	m.workflowWG.Wait()
}

func (m *Module) admitWorkflow() bool {
	m.workflowMu.Lock()
	defer m.workflowMu.Unlock()
	if m.cfg.WorkflowImages == nil || m.workflowCore == nil || m.workflowCtx.Err() != nil {
		return false
	}
	m.workflowWG.Add(1)
	return true
}

const workflowBuildCommand = "workflow.build"

func (m *Module) workflowCommands() []modkit.Command {
	source := []modproto.Arg{
		{Name: "source", Type: modproto.ArgString, Help: "Store selector (store/workflow)"},
		{Name: "path", Flag: "path", Type: modproto.ArgString, Help: "Workflowfile.yaml or its directory"},
	}
	name := modproto.Arg{Name: "name", Type: modproto.ArgString, Required: true, Help: "workflow name"}
	return []modkit.Command{
		modkit.WithResult[WorkflowImageValidation](modkit.Command{Command: modproto.Command{
			Path:    "workflow.validate",
			Summary: "Validate a workflow source directory without building it",
			HTTP:    &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/workflow-images/validate"},
			Args:    source,
		}, Handler: m.workflowHandler("workflow.validate", m.workflowValidate)}),
		modkit.WithResult[modproto.OperationStarted](modkit.Command{Command: modproto.Command{
			Path:    workflowBuildCommand,
			Summary: "Start a background build of a workflow image from a Workflowfile.yaml",
			Help:    "The daemon builds the workflow image as an operation. The CLI prints the operation log until the build ends, then the result; --detach prints only the operation id. An optional ROLE.md next to Workflowfile.yaml goes into the manifest field role (up to 500 characters; a longer file fails the build). It never enters the Goal block or a prompt.",
			HTTP:    &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/workflow-images/build"},
			Args: append(source,
				modproto.Arg{Name: "wait", Flag: "wait", Type: modproto.ArgBool, Help: "answer only when the operation ends; a failed build answers with its error"},
				modproto.Arg{Name: "initiator", Flag: "initiator", Type: modproto.ArgString, Help: "who started the operation, as the operations list shows it: ui, cli, compose, auto or onboarding"},
				modproto.Arg{Name: "detach", Flag: "detach", Type: modproto.ArgBool, Help: "CLI: print only the operation id and do not follow its log"}),
		}, Handler: m.workflowHandler(workflowBuildCommand, m.workflowBuild)}),
		modkit.WithResult[WorkflowImageList](modkit.Command{Command: modproto.Command{
			Path:    "workflow.ls",
			Summary: "List built workflow images",
			HTTP:    &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/workflow-images"},
		}, Handler: m.workflowHandler("workflow.ls", m.workflowLs)}),
		modkit.WithResult[WorkflowImageManifest](modkit.Command{Command: modproto.Command{
			Path:    "workflow.inspect",
			Summary: "Show a workflow image manifest",
			HTTP:    &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/workflow-images/{name}/{tag}"},
			Args:    []modproto.Arg{name, {Name: "tag", Type: modproto.ArgString, Default: "latest", Help: "tag or full digest"}},
		}, Handler: m.workflowHandler("workflow.inspect", m.workflowInspect)}),
		modkit.WithResult[WorkflowImageRemoveResult](modkit.Command{Command: modproto.Command{
			Path:    "workflow.rm",
			Summary: "Remove a workflow image tag, and its content when no tag remains",
			HTTP:    &modproto.HTTPRoute{Method: http.MethodDelete, Path: "/api/workflow-images/{name}/{tag}"},
			Args:    []modproto.Arg{name, {Name: "tag", Type: modproto.ArgString, Required: true, Help: "tag to remove"}},
		}, Handler: m.workflowHandler("workflow.rm", m.workflowRm)}),
	}
}

func (m *Module) workflowHandler(path string, run func(context.Context, modkit.Params) (any, error)) func(context.Context, modkit.Request) (any, error) {
	return func(ctx context.Context, r modkit.Request) (any, error) {
		if !m.admitWorkflow() {
			return nil, errUnavailable
		}
		defer m.workflowWG.Done()
		result, err := run(ctx, r.Params)
		return result, m.answer(path, workflowImageError(err))
	}
}

func workflowImageError(err error) error {
	var invalid *workflowarchive.InvalidError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &invalid):
		return modkit.Error{Status: 400, Code: "workflow_invalid", Msg: err.Error(), Data: map[string]any{"errors": invalid.Errors}}
	case errors.Is(err, workflowarchive.ErrInvalid):
		return modkit.Error{Status: 400, Code: "workflow_invalid", Msg: err.Error()}
	case errors.Is(err, tasks.ErrWorkflowVersionPublished):
		return modkit.Error{Status: 409, Code: "workflow_version_published", Msg: err.Error()}
	case errors.Is(err, tasks.ErrWorkflowImageInUse):
		return modkit.Error{Status: 409, Code: "workflow_in_use", Msg: err.Error()}
	case errors.Is(err, tasks.ErrWorkflowImageNotFound):
		return modkit.Error{Status: 404, Code: "not_found", Msg: err.Error()}
	case errors.Is(err, workflowarchive.ErrBadArchive):
		return modkit.Error{Status: 400, Code: "bad_archive", Msg: err.Error()}
	case errors.Is(err, workflowarchive.ErrDigestMismatch):
		return modkit.Error{Status: 400, Code: "workflow_digest_mismatch", Msg: err.Error()}
	default:
		return err
	}
}

func workflowTarget(p modkit.Params) (modproto.OperationCreateRequest, error) {
	req := modproto.OperationCreateRequest{Kind: workflowBuildCommand, Source: p.Trimmed("source"), Path: p.Trimmed("path"), Initiator: p.String("initiator")}
	switch {
	case req.Source != "" && req.Path != "":
		return req, modkit.Error{Status: 400, Code: "bad_source", Msg: "source and path are mutually exclusive"}
	case req.Source == "" && req.Path == "":
		return req, modkit.Error{Status: 400, Code: "missing_path", Msg: "workflow source path is required"}
	}
	return req, nil
}

func (m *Module) openWorkflowSource(ctx context.Context, req modproto.OperationCreateRequest) (string, *modkit.WorkflowSourceLease, error) {
	if req.Source == "" {
		return req.Path, nil, nil
	}
	lease, err := m.workflowCore.OpenWorkflowSource(ctx, req.Source)
	if err != nil {
		var ce *modkit.CoreError
		if errors.As(err, &ce) && (ce.Code == "bad_store" || ce.Code == "store_not_found") {
			err = modkit.Error{Status: ce.Status, Code: ce.Code, Msg: ce.Msg, Data: ce.Details}
		}
		return "", nil, err
	}
	return lease.Path, lease, nil
}

func parseWorkflowSource(path string) (*workflowfile.File, error) {
	f, err := workflowfile.Parse(path)
	if err != nil {
		return nil, modkit.Error{Status: 400, Code: "workflow_invalid", Msg: err.Error()}
	}
	return f, nil
}

func (m *Module) workflowValidate(parent context.Context, p modkit.Params) (any, error) {
	req, err := workflowTarget(p)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(m.workflowCtx, cancel)
	defer stop()
	path, source, err := m.openWorkflowSource(ctx, req)
	if err != nil {
		return nil, err
	}
	if source != nil {
		defer source.Close()
	}
	f, err := parseWorkflowSource(path)
	if err != nil {
		return nil, err
	}
	errs := m.cfg.WorkflowImages.Validate(f)
	if source != nil {
		if err := source.Check(ctx); err != nil {
			return nil, err
		}
	}
	return WorkflowImageValidation{Valid: len(errs) == 0, Name: f.Name, Version: f.WorkflowVersion, Pools: nonNil(f.Pools()), Files: nonNil(f.Files()), Errors: workflowValidationErrors(errs)}, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (m *Module) workflowLs(context.Context, modkit.Params) (any, error) {
	listed, err := m.cfg.WorkflowImages.List()
	if err != nil {
		return nil, err
	}
	rows := make([]WorkflowImageListing, 0, len(listed))
	for _, l := range listed {
		rows = append(rows, WorkflowImageListing{Name: l.Name, Tag: l.Tag, Version: l.Version, Digest: l.Digest, BuiltAt: l.BuiltAt})
	}
	return WorkflowImageList{Workflows: rows, Count: len(rows)}, nil
}

func (m *Module) workflowInspect(_ context.Context, p modkit.Params) (any, error) {
	tag := p.String("tag")
	if tag == "" {
		tag = "latest"
	}
	manifest, err := m.cfg.WorkflowImages.Inspect(p.String("name"), tag)
	if err != nil {
		return nil, err
	}
	return workflowManifestFrom(manifest)
}

func (m *Module) workflowRm(_ context.Context, p modkit.Params) (any, error) {
	name, tag := p.String("name"), p.String("tag")
	_, removed, err := m.cfg.WorkflowImages.Remove(name, tag)
	if err != nil {
		return nil, err
	}
	return WorkflowImageRemoveResult{Name: name, Tag: tag, Removed: true, ContentRemoved: removed}, nil
}

func (m *Module) workflowResult(manifest tasks.WorkflowImageManifest, created bool) (modproto.WorkflowImageBuildResult, error) {
	tags, err := m.cfg.WorkflowImages.Tags(manifest.Name, manifest.Digest)
	return modproto.WorkflowImageBuildResult{Name: manifest.Name, Version: manifest.Version, Digest: manifest.Digest, Tags: nonNil(tags), Created: created}, err
}
