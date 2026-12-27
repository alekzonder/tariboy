package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
)

func (a *API) prepare(ctx context.Context, r *core.Runtime, p startOperation) (op.Spec, op.Run, error) {
	var zero op.Spec
	if p.Method != "core.module.install" && p.Digest != "" {
		return zero, nil, invalid("unexpected digest")
	}
	for _, cmd := range a.Commands {
		if cmd.Method != p.Method {
			continue
		}
		if cmd.Definition.Model != "operation" {
			return zero, nil, invalid("command does not support background execution")
		}
		if _, err := cmd.Definition.ValidateParams(p.Params); err != nil {
			return zero, nil, invalid(err.Error())
		}
		run, err := builtin(ctx, r, p)
		if err != nil {
			return zero, nil, err
		}
		return a.wrap(ctx, p.Method, cmd.Summary, "daemon", run, nil)
	}
	owner, _, _ := strings.Cut(p.Method, ".")
	if !moduleproto.ValidName(owner) || strings.Count(p.Method, ".") != 2 {
		return zero, nil, invalid("unknown operation")
	}
	b, invoke, err := r.Modules.PrepareOperation(ctx, p.Method, p.Params)
	if err != nil {
		return zero, nil, dk.New("operation.unavailable", "Module operation unavailable or invalid parameters").WithHint("Review the command help and check tariboy module list.")
	}
	run := func(ctx context.Context, report *op.Reporter) (json.RawMessage, error) {
		return invoke(ctx, report.ID(), func(e moduleproto.Progress) {
			label := b.Operation.Stages[e.Stage]
			report.Report(op.Event{Stage: label, Message: label, Level: "INFO", Current: e.Current, Total: e.Total})
		})
	}
	return a.wrap(ctx, p.Method, b.Command.Path, owner, run, b.Operation)
}

func builtin(ctx context.Context, r *core.Runtime, p startOperation) (op.Run, error) {
	decode := json.NewDecoder(bytes.NewReader(p.Params))
	decode.DisallowUnknownFields()
	switch p.Method {
	case "core.image.build":
		var in build
		if decode.Decode(&in) != nil {
			return nil, invalid("invalid build parameters")
		}
		if err := in.validate(); err != nil {
			return nil, err
		}
		return func(ctx context.Context, out *op.Reporter) (json.RawMessage, error) {
			var stage string
			var started time.Time
			image, err := in.run(ctx, r, func(progress core.ImageProgress) {
				event := op.Event{Level: "INFO", Message: progress.Stage, Stage: progress.Stage, Current: int64(progress.Current), Total: int64(progress.Total)}
				if progress.Warning != "" {
					event.Message = progress.Warning
					event.Level = "WARN"
				}
				if progress.Stage != "" && progress.Stage != stage {
					if stage != "" {
						out.Report(op.Event{Level: "VERBOSE", Message: "Finished " + stage, Duration: time.Since(started)})
					}
					stage, started = progress.Stage, time.Now()
				}
				out.Report(event)
			})
			if err != nil {
				return nil, err
			}
			return json.Marshal(publicImage(image))
		}, nil
	case "core.image.push":
		var in push
		if decode.Decode(&in) != nil {
			return nil, invalid("invalid push parameters")
		}
		return transfer("Pushing image", func(ctx context.Context) (core.Image, error) { return r.Images.Push(ctx, in.Ref, in.Target) }), nil
	case "core.image.pull":
		var in reference
		if decode.Decode(&in) != nil {
			return nil, invalid("invalid pull parameters")
		}
		return transfer("Pulling image", func(ctx context.Context) (core.Image, error) { return r.Images.Pull(ctx, in.Ref) }), nil
	case "core.module.install":
		var in install
		if decode.Decode(&in) != nil || in.Approved == nil || p.Digest == "" {
			return nil, invalid("preview digest and approved permissions required")
		}
		if !filepath.IsAbs(in.Path) {
			return nil, absolutePath()
		}
		install, err := r.Modules.PrepareInstall(ctx, in.Path, *in.Approved, p.Digest)
		if err != nil {
			if len(dk.Public(err)) > 0 {
				return nil, err
			}
			return nil, dk.New("module.approval", "Module package or permissions could not be verified").WithHint("Preview the package again and approve its exact permissions.")
		}
		return func(ctx context.Context, out *op.Reporter) (json.RawMessage, error) {
			out.Report(op.Event{Stage: "Installing module", Message: "Installing approved package", Level: "INFO"})
			info, err := install(ctx)
			if err != nil {
				return nil, err
			}
			// Omit manifest text and arbitrary provider metadata from history.
			return json.Marshal(core.ModuleInfo{Enabled: info.Enabled, Running: info.Running, Manifest: moduleproto.Manifest{Name: clean(info.Manifest.Name), Version: clean(info.Manifest.Version), Protocol: info.Manifest.Protocol}})
		}, nil
	case "core.module.uninstall":
		var in uninstall
		if decode.Decode(&in) != nil {
			return nil, invalid("invalid uninstall parameters")
		}
		remove, err := r.Modules.PrepareUninstall(ctx, in.Name, in.Purge)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, out *op.Reporter) (json.RawMessage, error) {
			out.Report(op.Event{Stage: "Removing module", Message: "Removing selected installation", Level: "INFO"})
			return json.RawMessage("{}"), remove(ctx)
		}, nil
	}
	return nil, invalid("no executor for command")
}

func transfer(stage string, run func(context.Context) (core.Image, error)) op.Run {
	return func(ctx context.Context, out *op.Reporter) (json.RawMessage, error) {
		out.Report(op.Event{Stage: stage, Message: stage, Level: "INFO"})
		image, err := run(ctx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(publicImage(image))
	}
}

func clean(s string) string { return dk.New("operation", s).Message }
func publicImage(image core.Image) core.Image {
	image.Name = clean(image.Name)
	for _, list := range [][]string{image.Skills, image.Capabilities, image.Tags} {
		for i := range list {
			list[i] = clean(list[i])
		}
	}
	return image
}

func (a *API) wrap(ctx context.Context, method, title, executor string, run op.Run, schema *moduleproto.OperationSchema) (op.Spec, op.Run, error) {
	id, _ := logkit.IDs(ctx)
	spec := op.Spec{Kind: clean(method), Title: clean(title), Executor: clean(executor), Initiator: "operator", RequestID: id}
	spec.ProjectLog = func(e op.Event) op.Event {
		e.Component = spec.Executor
		e.Stage = clean(e.Stage)
		e.Message = clean(e.Message)
		return e
	}
	spec.ProjectResult = func(raw json.RawMessage) (json.RawMessage, error) {
		if schema != nil {
			result, err := schema.PublicResult(raw)
			if err != nil {
				return nil, dk.New("module.invalid_result", "Invalid module result").WithHint("Check for side effects before retrying.")
			}
			return result, nil
		}
		if len(raw) > 256<<10 {
			return nil, dk.New("operation.result_too_large", "Result cannot fit in history").WithHint("Inspect published state before retrying.")
		}
		return raw, nil
	}
	spec.ProjectError = func(err error) json.RawMessage {
		return diagnosticData(publicFindings(spec.Kind, err), id)
	}
	return spec, func(ctx context.Context, out *op.Reporter) (json.RawMessage, error) {
		ctx = logkit.WithIDs(ctx, id, out.ID())
		started := time.Now()
		a.logger.InfoContext(ctx, "Starting "+spec.Kind, "component", "operation")
		out.Report(op.Event{Level: "DEBUG", Message: "Starting " + spec.Kind})
		raw, err := run(ctx, out)
		event := op.Event{Level: "DEBUG", Message: "Finished " + spec.Kind, Duration: time.Since(started)}
		if err != nil {
			event.Level = "ERROR"
			problem := publicFindings(spec.Kind, err)[0]
			event.Code, event.Message = problem.Code, problem.Message
			if errors.Is(err, context.Canceled) {
				event.Code = "operation.canceled"
				event.Message = "Operation canceled"
			}
			a.logger.ErrorContext(ctx, event.Message, "component", "operation", "code", event.Code)
		}
		out.Report(event)
		return raw, err
	}, nil
}
