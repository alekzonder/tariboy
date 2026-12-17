package build

import (
	"context"
	"errors"
	"io/fs"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
)

// Progress describes a stage, a completed skill count or a warning. A final
// successful event distinguishes an unchanged image from a new publication.
type Progress struct {
	Stage, Warning   string
	Current, Total   int
	Finished, Cached bool
}

func (o Options) report(p Progress) {
	if o.Progress != nil {
		o.Progress(p)
	}
}

func (j *job) stage(name string) error {
	j.opts.report(Progress{Stage: name})
	return j.ctx.Err()
}

func failure(err error, code, message, hint string) *diagnostickit.Diagnostic {
	if errors.Is(err, fs.ErrPermission) {
		code, message, hint = "access", "Image access denied", "Check read permissions on the source and write permissions on the image store."
	}
	return diagnostickit.New("image."+code, message).WithHint(hint).WithCause(err)
}

func buildError(err error) error {
	var d *diagnostickit.Diagnostic
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &d):
		if errors.Is(err, fs.ErrPermission) {
			return failure(err, "", "", "").WithFile(d.File).WithField(d.Field).WithLine(d.Line)
		}
		return d
	default:
		return failure(err, "source_invalid", "Cannot load image source", "Check the source directory, inherited layers and lock files.")
	}
}

// BuildContext stops cooperatively through the last check before committing tags.
// A completed publication wins over a concurrent cancellation.
func BuildContext(ctx context.Context, opts Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	res, err := run(ctx, opts)
	if err != nil {
		return res, buildError(err)
	}
	stage := "Image built"
	if !res.Built {
		stage = "Image up to date"
	}
	opts.report(Progress{Stage: stage, Finished: true, Cached: !res.Built})
	return res, nil
}
