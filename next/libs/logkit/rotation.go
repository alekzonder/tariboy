package logkit

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxFiles = 1000

var errUnsafeLog = errors.New("unsafe log file")

func directory(path string) (*os.Root, error) {
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0002 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errUnsafeLog
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		dir.Close()
		return nil, errUnsafeLog
	}
	return dir, nil
}

func validate(info os.FileInfo) error {
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return errUnsafeLog
	}
	return nil
}

// Hold a directory lock only while changing or selecting archive names.
func lockDirectory(dir *os.Root, mode int) (*os.File, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(d.Fd()), mode); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

var errRotated = errors.New("log rotated during open")

func openFile(dir *os.Root, name string, flags int, expected os.FileInfo) (*os.File, error) {
	before, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && flags&os.O_CREATE != 0 {
		flags |= os.O_EXCL
	} else if err != nil {
		return nil, err
	} else if err = validate(before); err != nil {
		return nil, err
	}
	if expected != nil && !os.SameFile(before, expected) {
		return nil, errRotated
	}
	f, err := dir.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = validate(info)
		if err == nil && before != nil && !os.SameFile(info, before) {
			err = errRotated
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func Open(path string, o Options) (*Log, error) {
	if o.MaxSize < 0 || o.MaxFiles < 0 || o.MaxFiles > maxFiles || o.MaxAge < 0 {
		return nil, errors.New("invalid log limits")
	}
	if o.MaxSize == 0 {
		o.MaxSize = 20_000_000
	}
	if o.MaxFiles == 0 {
		o.MaxFiles = 5
	}
	if o.MaxAge == 0 {
		o.MaxAge = 14 * 24 * time.Hour
	}
	dir, err := directory(path)
	if err != nil {
		return nil, err
	}
	l := &Log{opts: o, dir: dir, name: filepath.Base(path)}
	if err = l.prepare(); err != nil {
		l.Close()
		return nil, err
	}
	l.SetLevel(o.Level)
	l.Logger = slog.New(handler{log: l, component: o.Component})
	return l, nil
}

func (l *Log) prepare() error {
	lock, err := lockDirectory(l.dir, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := l.archives(false); err != nil {
		return err
	}
	f, err := openFile(l.dir, l.name, os.O_CREATE|os.O_APPEND|os.O_RDWR, nil)
	if err != nil {
		return err
	}
	l.file = f
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if time.Since(info.ModTime()) > l.opts.MaxAge {
		return l.rotate(info)
	}
	// Separate a torn final record from the next successful append.
	if info.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], info.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			_, err = f.Write([]byte{'\n'})
		}
	}
	return err
}

func archive(name string, i int) string { return name + "." + strconv.Itoa(i) }
func indices(dir *os.Root, name string) ([]int, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, entry := range names {
		suffix, ok := strings.CutPrefix(entry, name+".")
		if !ok {
			continue
		}
		i, err := strconv.Atoi(suffix)
		if err == nil && i > 0 && i < maxFiles && strconv.Itoa(i) == suffix {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out, nil
}

func (l *Log) archives(shift bool) error {
	list, err := indices(l.dir, l.name)
	if err != nil {
		return err
	}
	for _, i := range list {
		name := archive(l.name, i)
		info, err := l.dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err = validate(info); err != nil {
			return err
		}
		dest := i
		if shift {
			dest++
		}
		if dest >= l.opts.MaxFiles || time.Since(info.ModTime()) > l.opts.MaxAge {
			err = l.dir.Remove(name)
		} else if shift {
			err = l.dir.Rename(name, archive(l.name, dest))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (l *Log) rotate(info os.FileInfo) error {
	current, err := l.dir.Lstat(l.name)
	if err != nil || !os.SameFile(current, info) || validate(current) != nil {
		return errUnsafeLog
	}
	expired := time.Since(info.ModTime()) > l.opts.MaxAge
	if err = l.archives(!expired); err != nil {
		return err
	}
	if l.opts.MaxFiles == 1 || expired {
		err = l.dir.Remove(l.name)
	} else {
		err = l.dir.Rename(l.name, archive(l.name, 1))
	}
	if err != nil {
		return err
	}
	if err = l.file.Close(); err != nil {
		return err
	}
	l.file, err = openFile(l.dir, l.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, nil)
	return err
}

func (l *Log) write(b []byte, lockMode int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failure != nil {
		return l.failure
	}
	if l.file == nil {
		return os.ErrClosed
	}
	info, err := l.file.Stat()
	if err == nil && info.Size() > 0 && (info.Size()+int64(len(b)) > l.opts.MaxSize || time.Since(info.ModTime()) > l.opts.MaxAge) {
		var lock *os.File
		lock, err = lockDirectory(l.dir, lockMode)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if err == nil {
			defer lock.Close()
			err = l.rotate(info)
		}
	}
	if err == nil {
		_, err = l.file.Write(b)
	}
	l.failure = err
	return err
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.failure
	if l.file != nil {
		err = errors.Join(err, l.file.Close())
		l.file = nil
	}
	return errors.Join(err, l.dir.Close())
}

// WriteJSON appends one JSON line to a dedicated rotating file. The caller
// must restrict fields before writing. Do not mix with the system logger.
func (l *Log) WriteJSON(record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return l.write(append(data, '\n'), syscall.LOCK_EX|syscall.LOCK_NB)
}
