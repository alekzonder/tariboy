package core_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func attachmentThread(t *testing.T) (core.Options, *core.Runtime, core.AttachmentUpload) {
	t.Helper()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	th, err := r.Threads.Create(t.Context(), core.ThreadConfig{CWD: t.TempDir(), Harness: "opencode", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	return o, r, core.AttachmentUpload{ThreadID: th.ID, CWD: th.CWD, InstallationID: "daemon", PrincipalID: "alice", Files: []core.AttachmentFile{{Name: "a.log", Size: 3}, {Name: "a.log"}}}
}

func receiveAttachments(w []io.Writer) error {
	_, err := io.WriteString(w[0], "a\x00b")
	return err
}

func TestThreadAttachments(t *testing.T) {
	ctx := t.Context()
	o, r, m := attachmentThread(t)
	batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Threads.SetArchived(ctx, m.ThreadID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal("upload to archive", err)
	}
	if err := r.Threads.SetArchived(ctx, m.ThreadID, false); err != nil {
		t.Fatal(err)
	}
	if len(batch.Files) != 2 || !strings.HasPrefix(batch.BatchID, "attachment_") {
		t.Fatal(batch)
	}
	if expires, err := time.Parse(time.RFC3339, batch.ExpiresAt); err != nil || time.Until(expires) < 23*time.Hour {
		t.Fatal(batch, err)
	}
	for i, want := range []string{"a\x00b", ""} {
		f := batch.Files[i]
		data, err := os.ReadFile(f.Path)
		if err != nil || string(data) != want || f.Size != int64(len(want)) || f.Name != "a.log" || f.Path != filepath.Join(o.BaseDir, "attachments", batch.BatchID, fmt.Sprintf("%02d.log", i+1)) {
			t.Fatal(f, data, err)
		}
		if stat, err := os.Lstat(f.Path); err != nil || stat.Mode() != 0600 {
			t.Fatal(stat, err)
		}
	}
	if batch.Suffix != fmt.Sprintf("Attachments (%s)\n- \"a.log\" → %q\n- \"a.log\" → %q", batch.BatchID, batch.Files[0].Path, batch.Files[1].Path) {
		t.Fatal(batch.Suffix)
	}
	ids := []string{batch.BatchID}
	p := core.ThreadSend{ID: m.ThreadID, Text: "why?\n\n" + batch.Suffix, ClientRequestID: "request"}
	if _, err := r.Threads.SendAttachments(ctx, p, "bob", batch.BatchID); err == nil {
		t.Fatal("cross-principal send")
	}
	invalid := p
	invalid.Text = "prefix" + batch.Suffix
	if _, err := r.Threads.SendAttachments(ctx, invalid, "alice", batch.BatchID); err == nil {
		t.Fatal("bad suffix")
	}
	if info, err := r.Threads.AttachmentInfo(ctx, m.ThreadID, ids); err != nil || len(info) != 0 {
		t.Fatal(info, err)
	}
	ack, err := r.Threads.SendAttachments(ctx, p, "alice", batch.BatchID)
	if err != nil || ack.ClientRequestID != "request" {
		t.Fatal(ack, err)
	}
	awaitIteration(t, func() bool { th, err := r.Threads.Get(ctx, p.ID); return err == nil && th.Status == "permission" })
	if _, err := r.Threads.SendAttachments(ctx, p, "alice", batch.BatchID); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	fresh, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	active, err := r.Threads.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	later := core.ThreadSend{ID: p.ID, Text: fresh.Suffix, ClientRequestID: "later"}
	if _, err := r.Threads.SendAttachments(ctx, later, "alice", fresh.BatchID); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	if err := r.Threads.Cancel(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { th, err := r.Threads.Get(ctx, p.ID); return err == nil && th.Status == "ready" })
	later.RunID, later.RequestID = active.RunID, active.RequestID
	if _, err := r.Threads.SendAttachments(ctx, later, "alice", fresh.BatchID); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	if info, err := r.Threads.AttachmentInfo(ctx, p.ID, []string{fresh.BatchID}); err != nil || len(info) != 0 {
		t.Fatal("busy delivery pinned unused batch", info, err)
	}
	sockets, err := filepath.Glob(filepath.Join(o.RuntimeDir, "*.thread"))
	if err != nil || len(sockets) != 1 {
		t.Fatal(sockets, err)
	}
	socket := sockets[0]
	if err := os.Rename(socket, socket+".moved"); err != nil {
		t.Fatal(err)
	}
	_, dialErr := r.Threads.SendAttachments(ctx, core.ThreadSend{ID: p.ID, Text: fresh.Suffix}, "alice", fresh.BatchID)
	if err := os.Rename(socket+".moved", socket); err != nil {
		t.Fatal(err)
	}
	if dialErr == nil {
		t.Fatal("missing socket accepted input")
	}
	if info, err := r.Threads.AttachmentInfo(ctx, p.ID, []string{fresh.BatchID}); err != nil || len(info) != 0 {
		t.Error("failed connection pinned unused batch", info, err)
	}
	if err := r.Threads.Unload(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if info, err := r.Threads.AttachmentInfo(ctx, p.ID, ids); err != nil || !reflect.DeepEqual(info, []core.AttachmentBatch{batch}) {
		t.Fatal(info, err)
	}
	if err := r.Threads.Remove(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(batch.Files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if info, err := r.Threads.AttachmentInfo(ctx, p.ID, ids); !errors.Is(err, core.ErrAttachmentNotFound) || len(info) != 0 {
		t.Fatal(info, err)
	}
}

func TestAttachmentValidation(t *testing.T) {
	o, r, m := attachmentThread(t)
	ctx := t.Context()
	for _, name := range []string{"", ".", "..", "../x", "x\\y", "a\u202eb", "\xff", "\n", strings.Repeat("x", 256)} {
		m.Files[0].Name = name
		if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); !errors.Is(err, core.ErrAttachmentInvalid) {
			t.Fatal(name, err)
		}
	}
	m.Files[0].Name = "a.log"
	for _, size := range []int64{-1, 2, 4, 26 << 20} {
		m.Files[0].Size = size
		if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); err == nil {
			t.Fatal(size)
		}
	}
	m.Files[0].Size = 3
	for _, files := range [][]core.AttachmentFile{make([]core.AttachmentFile, 9), {{Name: "a", Size: 25 << 20}, {Name: "b", Size: 25 << 20}, {Name: "c", Size: 1}}} {
		tooLarge := m
		tooLarge.Files = files
		if _, err := r.Threads.UploadAttachments(ctx, "alice", tooLarge, receiveAttachments); !errors.Is(err, core.ErrAttachmentLimit) {
			t.Fatal(err)
		}
	}
	allowed := true
	guarded := rpckit.WithAuthorization(ctx, func() bool { return allowed })
	if _, err := r.Threads.UploadAttachments(guarded, "alice", m, func(w []io.Writer) error { allowed = false; return receiveAttachments(w) }); !errors.Is(err, core.ErrAttachmentDenied) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, err := r.Threads.UploadAttachments(cancelled, "alice", m, func(w []io.Writer) error { cancel(); return receiveAttachments(w) }); err == nil {
		t.Fatal("canceled upload published")
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, func([]io.Writer) error { return syscall.ENOSPC }); !errors.Is(err, core.ErrAttachmentQuota) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(o.BaseDir, "attachments")); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestAttachmentExpiry(t *testing.T) {
	o, r, m := attachmentThread(t)
	ctx := t.Context()
	batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(o.BaseDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE attachments SET expires_at=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendAttachments(ctx, core.ThreadSend{ID: m.ThreadID, Text: batch.Suffix}, "alice", batch.BatchID); err == nil {
		t.Fatal("expired batch accepted")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	runtimeForIteration(t, o)
	if _, err := os.Stat(batch.Files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestAttachmentConcurrentReservations(t *testing.T) {
	ctx := t.Context()
	o, r, m := attachmentThread(t)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	result := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := r.Threads.UploadAttachments(ctx, "alice", m, func(w []io.Writer) error {
				started <- struct{}{}
				select {
				case <-release:
					return receiveAttachments(w)
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			result <- err
		}()
	}
	for range 2 {
		select {
		case <-started:
		case err := <-result:
			t.Fatal(err)
		case <-time.After(5 * time.Second):
			t.Fatal("upload did not start")
		}
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); !errors.Is(err, core.ErrAttachmentBusy) {
		t.Error(err)
	}
	if err := r.Threads.Remove(ctx, m.ThreadID); err != nil {
		t.Error(err)
	}
	close(release)
	for range 2 {
		if err := <-result; !errors.Is(err, core.ErrAttachmentNotFound) {
			t.Error(err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(o.BaseDir, "attachments")); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestAttachmentLinkSubstitution(t *testing.T) {
	ctx := t.Context()
	o, r, m := attachmentThread(t)
	external := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(external, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	replace := func(path string) error {
		if err := os.Remove(path); err != nil {
			return err
		}
		return os.Symlink(external, path)
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, func(w []io.Writer) error {
		if err := receiveAttachments(w); err != nil {
			return err
		}
		matches, err := filepath.Glob(filepath.Join(o.BaseDir, "attachments", ".attachment_*", "01.log"))
		if err != nil || len(matches) != 1 {
			t.Fatal(matches, err)
		}
		return replace(matches[0])
	}); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal("published substituted file", err)
	}
	b, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if err := replace(b.Files[0].Path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendAttachments(ctx, core.ThreadSend{ID: m.ThreadID, Text: b.Suffix}, "alice", b.BatchID); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal("sent substituted file", err)
	}
	if err := r.Threads.Remove(ctx, m.ThreadID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(external); err != nil || string(data) != "abc" {
		t.Fatal(string(data), err)
	}
}

func TestAttachmentQuotaAndRecovery(t *testing.T) {
	o, r, m := attachmentThread(t)
	ctx := t.Context()
	b, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(o.BaseDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE attachments SET size=?,state='uploading'", 5<<30); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, func([]io.Writer) error { t.Fatal("read before reservation"); return nil }); !errors.Is(err, core.ErrAttachmentQuota) {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(o.BaseDir, "attachments")
	orphan := filepath.Join(dir, ".attachment_00000000-0000-4000-8000-000000000000")
	unrelated := filepath.Join(dir, "attachment_other")
	for _, path := range []string{orphan, unrelated} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	r = runtimeForIteration(t, o)
	for _, path := range []string{orphan, b.Files[0].Path} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(path, err)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); err != nil {
		t.Fatal(err)
	}
}
