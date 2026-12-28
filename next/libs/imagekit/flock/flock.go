// Package flock serializes work between standalone processes with advisory file
// locks.
package flock

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock takes an exclusive lock on the file at path, creating the file and its
// parent directories, and returns its release. It blocks until the lock is
// free; the kernel drops it when the process exits. When the holder removed
// the file before releasing it, Lock locks the file now at path instead, so
// a holder may remove its lock file.
func Lock(path string) (func(), error) {
	return LockContext(context.Background(), path)
}

// LockContext lets an operation abandon a lock wait on cancellation.
func LockContext(ctx context.Context, path string) (func(), error) {
	return lock(ctx, path, syscall.LOCK_EX)
}

func lock(ctx context.Context, path string, flags int) (func(), error) {
	if ctx.Done() != nil {
		flags |= syscall.LOCK_NB
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := lockOnce(path, flags)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Millisecond):
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		if same(f, path) {
			return func() { f.Close() }, nil
		}
		f.Close()
	}
}

func lockOnce(path string, flags int) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), flags); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// same reports whether the locked file f is still the file at path.
func same(f *os.File, path string) bool {
	held, err := f.Stat()
	if err != nil {
		return false
	}
	now, err := os.Stat(path)
	return err == nil && os.SameFile(held, now)
}

// Images excludes all readers and writers of images under dir.
func Images(dir string) (func(), error) {
	return Lock(filepath.Join(filepath.Clean(dir)+".locks", "store"))
}

// Image permits parallel publication of different names. Lock files live
// outside removable name directories. Raw refs never become lock paths.
func Image(dir, name string) (func(), error) {
	return ImageContext(context.Background(), dir, name)
}
func ImageContext(ctx context.Context, dir, name string) (func(), error) {
	release, err := lock(ctx, filepath.Join(filepath.Clean(dir)+".locks", "store"), syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	unlock, err := LockContext(ctx, filepath.Join(filepath.Clean(dir)+".locks", fmt.Sprintf("%x", sha256.Sum256([]byte(name)))))
	if err != nil {
		release()
		return nil, err
	}
	return func() { unlock(); release() }, nil
}
