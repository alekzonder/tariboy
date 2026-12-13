package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

type workflowOutcome struct {
	reply modproto.OperationStarted
	err   error
}

func (m *Module) workflowBuild(ctx context.Context, p modkit.Params) (any, error) {
	req, err := workflowTarget(p)
	if err != nil {
		return nil, err
	}
	lease, err := m.workflowCore.OpenOperation(m.workflowCtx, req)
	if err != nil {
		return nil, err
	}
	done := make(chan workflowOutcome, 1)
	// The admitted request keeps the group nonempty through this handoff.
	m.workflowWG.Go(func() {
		defer lease.Close()
		done <- m.finishWorkflowBuild(req, lease)
	})
	if p["wait"] != true {
		return lease.Started, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-done:
		return out.reply, out.err
	}
}

func (m *Module) finishWorkflowBuild(req modproto.OperationCreateRequest, lease *modkit.OperationLease) workflowOutcome {
	ctx, cancel := context.WithCancel(m.workflowCtx)
	defer cancel()
	go func() {
		select {
		case <-lease.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	report, err := m.workflowReport(ctx, req, lease)
	// The opening response can end before the final acknowledgement arrives.
	reply, finishErr := lease.Finish(m.workflowCtx, report)
	if finishErr != nil {
		return workflowOutcome{err: finishErr}
	}
	return workflowOutcome{reply: reply, err: err}
}

func (m *Module) workflowReport(ctx context.Context, req modproto.OperationCreateRequest, lease *modkit.OperationLease) (report modproto.OperationFinishRequest, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
			report = modproto.OperationFinishRequest{Failure: &modproto.OperationFailure{Code: "internal", Message: err.Error()}}
		}
	}()
	result, err := m.publishWorkflow(ctx, req, lease)
	if err == nil {
		report.WorkflowResult = &result
		return report, nil
	}
	err = workflowImageError(err)
	failure := &modproto.OperationFailure{Code: "build_failed", Message: err.Error()}
	var public modkit.Error
	if errors.As(err, &public) {
		failure.Code, failure.Message = public.Code, public.Msg
	}
	report.Failure = failure
	return report, err
}

func (m *Module) publishWorkflow(ctx context.Context, req modproto.OperationCreateRequest, lease *modkit.OperationLease) (modproto.WorkflowImageBuildResult, error) {
	var zero modproto.WorkflowImageBuildResult
	path, source, err := m.openWorkflowSource(ctx, req)
	if err != nil {
		return zero, err
	}
	if source != nil {
		defer source.Close()
	}
	if err := lease.Append(ctx, "parse "+path); err != nil {
		return zero, err
	}
	f, err := parseWorkflowSource(path)
	if err != nil {
		return zero, err
	}
	if err := lease.Append(ctx, fmt.Sprintf("validate and publish workflow %s %s", f.Name, f.WorkflowVersion)); err != nil {
		return zero, err
	}
	manifest, created, err := m.cfg.WorkflowImages.PublishChecked(ctx, f, func() error {
		if source != nil {
			if err := source.Check(ctx); err != nil {
				return err
			}
		}
		select {
		case <-lease.Done():
			return context.Canceled
		default:
			return ctx.Err()
		}
	})
	if err != nil {
		var invalid *workflowarchive.InvalidError
		if errors.As(err, &invalid) {
			for _, item := range invalid.Errors {
				if logErr := lease.Append(ctx, fmt.Sprintf("invalid: %s %s: %s", item.Code, item.Path, item.Message)); logErr != nil {
					return zero, logErr
				}
			}
		}
		return zero, err
	}
	result, err := m.workflowResult(manifest, created)
	if err != nil {
		return zero, err
	}
	line := fmt.Sprintf("%s %s is already published with digest %s", result.Name, result.Version, result.Digest)
	if created {
		line = fmt.Sprintf("published %s %s digest %s, tags %s", result.Name, result.Version, result.Digest, strings.Join(result.Tags, ", "))
	}
	return result, lease.Append(ctx, line)
}
