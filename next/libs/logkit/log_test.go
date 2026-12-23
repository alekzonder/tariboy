package logkit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestRotateRead(t *testing.T) {
	path := t.TempDir() + "/log"
	l, e := Open(path, Options{MaxSize: 1})
	check(t, e)
	defer l.Close()
	ctx := WithIDs(t.Context(), "req", 42)
	if req, op := IDs(ctx); req != "req" || op != 42 {
		t.Fatal(req, op)
	}
	logger := l.Logger.With("component", "image", "secret", "private")
	logger.Debug("filtered")
	if s, e := os.Stat(path); e != nil || s.Size() != 0 || s.Mode().Perm() != 0600 {
		t.Fatal(s, e)
	}
	for i := range 7 {
		logger.WarnContext(ctx, fmt.Sprint(i), "code", "image.build", "error", errors.New("private"))
	}
	if _, e := os.Stat(path + ".5"); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	for _, suffix := range []string{"", ".1", ".2", ".3", ".4"} {
		b, e := os.ReadFile(path + suffix)
		check(t, e)
		if strings.Contains(string(b), "private") {
			t.Fatal(string(b))
		}
	}
	f := Filter{Level: slog.LevelWarn, RequestID: "req", OperationID: 42, Component: "image", Since: time.Now().Add(-time.Hour), Tail: 2, Follow: true}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var got []string
	e = Read(c, path, f, func(r Record) error {
		got = append(got, r.Message)
		if r.Code != "image.build" {
			t.Fatal(r)
		}
		if len(got) == 2 {
			logger.InfoContext(ctx, "skip")
			logger.WarnContext(ctx, "next", "code", "image.build")
		}
		if len(got) == 3 {
			cancel()
		}
		return nil
	})
	if !errors.Is(e, context.Canceled) || strings.Join(got, ",") != "5,6,next" {
		t.Fatal(got, e)
	}
}

func TestUnsafeAndExpired(t *testing.T) {
	p := t.TempDir() + "/log"
	check(t, os.WriteFile(p, []byte("malformed\n"), 0600))
	check(t, Read(t.Context(), p, Filter{}, func(Record) error { t.Fatal("malformed"); return nil }))
	old := time.Now().Add(-15 * 24 * time.Hour)
	check(t, os.Chtimes(p, old, old))
	l, e := Open(p, Options{Level: slog.LevelDebug})
	check(t, e)
	l.Logger.Debug("Bearer private")
	check(t, l.Close())
	b, e := os.ReadFile(p)
	check(t, e)
	if len(b) == 0 || strings.Contains(string(b), "private") || strings.Contains(string(b), "malformed") {
		t.Fatal(string(b))
	}
	check(t, os.Symlink(p, p+".1"))
	if _, e = Open(p, Options{}); e == nil {
		t.Fatal("accepted symlink")
	}
	if e = Read(t.Context(), p, Filter{}, func(Record) error { return nil }); e == nil {
		t.Fatal("followed symlink")
	}
}

func TestCurrentSymlink(t *testing.T) {
	p := t.TempDir() + "/log"
	check(t, os.WriteFile(p+".other", nil, 0600))
	check(t, os.Symlink("log.other", p))
	if _, e := Open(p, Options{}); e == nil {
		t.Fatal("opened symlink")
	}
	if e := Read(t.Context(), p, Filter{}, func(Record) error { return nil }); e == nil {
		t.Fatal("read symlink")
	}
}

func TestPartial(t *testing.T) {
	p := t.TempDir() + "/log"
	check(t, os.WriteFile(p, []byte("partial"), 0600))
	l, e := Open(p, Options{})
	check(t, e)
	l.Logger.Info("safe")
	check(t, l.Close())
	var out []string
	check(t, Read(t.Context(), p, Filter{}, func(r Record) error { out = append(out, r.Message); return nil }))
	if strings.Join(out, ",") != "safe" {
		t.Fatal(out)
	}
}

func TestRotationDuringRead(t *testing.T) {
	p := t.TempDir() + "/log"
	l, e := Open(p, Options{MaxSize: 1})
	check(t, e)
	defer l.Close()
	l.Logger.Info("first")
	l.Logger.Info("second")
	var got []string
	check(t, Read(t.Context(), p, Filter{}, func(r Record) error {
		got = append(got, r.Message)
		if len(got) == 1 {
			l.Logger.Info("third")
		}
		return nil
	}))
	if strings.Join(got, ",") != "first,second,third" {
		t.Fatal(got)
	}
}

func TestFollowExpiredRestart(t *testing.T) {
	p := t.TempDir() + "/log"
	l, err := Open(p, Options{})
	check(t, err)
	l.Logger.Info("before restart")
	check(t, l.Close())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var got []string
	err = Read(ctx, p, Filter{Follow: true}, func(r Record) error {
		got = append(got, r.Message)
		if len(got) == 1 {
			old := time.Now().Add(-15 * 24 * time.Hour)
			check(t, os.Chtimes(p, old, old))
			fresh, e := Open(p, Options{})
			check(t, e)
			fresh.Logger.Info("new")
			return fresh.Close()
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || strings.Join(got, ",") != "before restart,new" {
		t.Fatal(got, err)
	}
}

func TestFollowConcurrentRotation(t *testing.T) {
	p := t.TempDir() + "/log"
	const count = 80
	l, err := Open(p, Options{MaxSize: 1, MaxFiles: count})
	check(t, err)
	l.Logger.Info("0")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		for i := 1; i < count; i++ {
			l.Logger.Info(fmt.Sprint(i))
		}
		done <- l.Close()
	}()
	n := 0
	err = Read(ctx, p, Filter{Follow: true}, func(r Record) error {
		if r.Message != fmt.Sprint(n) {
			return fmt.Errorf("want %d got %s", n, r.Message)
		}
		n++
		if n == count {
			cancel()
		}
		return nil
	})
	check(t, <-done)
	if !errors.Is(err, context.Canceled) || n != count {
		t.Fatal(n, err)
	}
}

func TestMissingCurrentAfterRotation(t *testing.T) {
	for _, follow := range []bool{false, true} {
		t.Run(fmt.Sprintf("follow=%t", follow), func(t *testing.T) {
			p := t.TempDir() + "/log"
			l, err := Open(p, Options{MaxSize: 1})
			check(t, err)
			l.Logger.Info("first")
			l.Logger.Info("second")
			check(t, l.Close())
			check(t, os.Rename(p+".1", p+".2"))
			check(t, os.Rename(p, p+".1"))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var got []string
			err = Read(ctx, p, Filter{Follow: follow, Tail: 2}, func(r Record) error {
				got = append(got, r.Message)
				if follow && len(got) == 2 {
					fresh, e := Open(p, Options{})
					check(t, e)
					fresh.Logger.Info("new")
					return fresh.Close()
				}
				if len(got) == 3 {
					cancel()
				}
				return nil
			})
			if follow {
				if !errors.Is(err, context.Canceled) || strings.Join(got, ",") != "first,second,new" {
					t.Fatal(got, err)
				}
			} else if err != nil || strings.Join(got, ",") != "first,second" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestGroupedFieldsCannotReplaceTopLevelMetadata(t *testing.T) {
	path := t.TempDir() + "/log"
	l, err := Open(path, Options{})
	check(t, err)
	l.Logger.With("component", "image", "code", "start").WithGroup("detail").With("component", "client").Info("building", "code", "override")
	check(t, l.Close())
	var got []Record
	check(t, Read(t.Context(), path, Filter{}, func(r Record) error { got = append(got, r); return nil }))
	if len(got) != 1 || got[0].Component != "image" || got[0].Code != "start" {
		t.Fatal(got)
	}
}
