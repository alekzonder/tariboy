package tasks

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

type WorkflowImageManifest = workflowimage.Manifest
type WorkflowImageListing = workflowimage.Listing

var (
	ErrWorkflowImageNotFound    = workflowimage.ErrNotFound
	ErrWorkflowVersionPublished = workflowimage.ErrVersionPublished
	ErrWorkflowImageInUse       = workflowimage.ErrInUse
)

// WorkflowImages serves the workflow commands, prompt preparer and script worker.
type WorkflowImages struct {
	registry *workflowimage.Registry
	clock    func() time.Time
}

// OpenWorkflowImages recovers interrupted publications before queues follow
// their tags. Resolution inside a queue transaction must stay local.
func (s *WorkflowEngine) OpenWorkflowImages(ctx context.Context, dir string) *WorkflowImages {
	r := &workflowimage.Registry{Store: &workflowimage.Store{Dir: dir}, DB: s.db}
	if err := r.Reconcile(); err != nil {
		s.logger().Warn("reconcile workflow images", "err", err)
	}
	s.SetWorkflowResolver(func(ref string) (string, error) {
		name, tag := ref, ""
		if i := strings.LastIndex(ref, ":"); i >= 0 {
			name, tag = ref[:i], ref[i+1:]
		}
		return r.Store.Resolve(name, tag)
	})
	if err := s.FollowQueueWorkflows(ctx, ""); err != nil {
		s.logger().Warn("follow queue workflows", "err", err)
	}
	r.OnPublished = func(name string) {
		if err := s.FollowQueueWorkflows(context.Background(), name); err != nil {
			s.logger().Warn("follow queue workflows", "workflow", name, "err", err)
		}
	}
	return &WorkflowImages{registry: r, clock: s.clock}
}

func (w *WorkflowImages) Validate(src *workflowfile.File) []workflowfile.ValidationError {
	return workflowimage.Validate(src)
}

func (w *WorkflowImages) PublishChecked(src *workflowfile.File, check func() error) (WorkflowImageManifest, bool, error) {
	return w.registry.PublishChecked(src, w.clock(), check)
}

func (w *WorkflowImages) Import(archive io.Reader, size int64, stagingRoot string) (WorkflowImageManifest, bool, error) {
	return w.registry.Import(archive, size, stagingRoot, w.clock())
}

func (w *WorkflowImages) Remove(name, tag string) (string, bool, error) {
	return w.registry.Remove(name, tag)
}

func (w *WorkflowImages) List() ([]WorkflowImageListing, error) {
	return w.registry.Store.List()
}

func (w *WorkflowImages) Inspect(name, tagOrDigest string) (WorkflowImageManifest, error) {
	return w.registry.Store.Inspect(name, tagOrDigest)
}

func (w *WorkflowImages) Tags(name, digest string) ([]string, error) {
	return w.registry.Store.Tags(name, digest)
}

func (w *WorkflowImages) Export(out io.Writer, name, tagOrDigest string) (WorkflowImageManifest, error) {
	return w.registry.Store.Export(out, name, tagOrDigest)
}

func (w *WorkflowImages) FilePath(name, digest, rel string) (string, error) {
	return w.registry.Store.FilePath(name, digest, rel)
}

func (w *WorkflowImages) ContentDir(name, digest string) string {
	return w.registry.Store.ContentDir(name, digest)
}
