package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Verify both the path and the opened directory to reject symlink substitution.
func (s *Threads) attachmentRoot() (*os.Root, error) {
	path := filepath.Join(s.r.opts.BaseDir, "attachments")
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, ErrAttachmentConflict
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, ErrAttachmentConflict
	}
	return root, nil
}

func syncAttachmentDir(root *os.Root, dir string) error {
	d, err := root.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

type attachmentWriter struct {
	ctx  context.Context
	file *os.File
	left int64
	err  error
}

func (w *attachmentWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.left {
		w.err = ErrAttachmentInvalid
		return 0, w.err
	}
	n, err := w.file.Write(p)
	w.left -= int64(n)
	w.err = err
	return n, err
}

func writeAttachments(ctx context.Context, root *os.Root, tmp string, files []AttachmentFile, receive func([]io.Writer) error) (err error) {
	writers := make([]io.Writer, len(files))
	opened := make([]attachmentWriter, len(files))
	for i, f := range files {
		file, openErr := root.OpenFile(filepath.Join(tmp, filepath.Base(f.Path)), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
		if openErr != nil {
			return openErr
		}
		defer func() { err = errors.Join(err, file.Close()) }()
		opened[i] = attachmentWriter{ctx: ctx, file: file, left: f.Size}
		writers[i] = &opened[i]
	}
	if err := receive(writers); err != nil {
		return err
	}
	for _, w := range opened {
		if w.err != nil {
			return w.err
		}
		if w.left != 0 {
			return ErrAttachmentInvalid
		}
		if err := w.file.Sync(); err != nil {
			return err
		}
	}
	return syncAttachmentDir(root, tmp)
}

func (s *Threads) checkAttachmentFiles(b AttachmentBatch) error {
	root, err := s.attachmentRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(b.BatchID)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return ErrAttachmentConflict
	}
	for _, f := range b.Files {
		info, err := root.Lstat(filepath.Join(b.BatchID, filepath.Base(f.Path)))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != f.Size {
			return ErrAttachmentConflict
		}
	}
	return nil
}
