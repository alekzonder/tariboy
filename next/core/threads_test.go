package core_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestThreadLifecycle(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	runs := make(chan string, 10)
	release := make(chan struct{})
	o.PrepareThread = func(ctx context.Context, id, run, harness string) (string, error) {
		runs <- run
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return "http://127.0.0.1:1/secret/v1", nil
	}
	r := runtimeForIteration(t, o)
	cwd := t.TempDir()
	config := core.ThreadConfig{CWD: cwd, Harness: "opencode", PermissionMode: "default", Model: "fake"}
	a, err := r.Threads.Create(ctx, config)
	if err != nil || a.Status != "new" || len(runs) != 0 {
		t.Fatal(a, err)
	}
	id := a.ID
	if list, err := r.Threads.List(ctx, cwd); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if list, err := r.Threads.List(ctx, o.BaseDir); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	result := make(chan error, 3)
	go func() { result <- r.Threads.Send(ctx, id, "reject") }()
	var first string
	select {
	case first = <-runs:
	case err := <-result:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("launch timeout")
	}
	batch, watchErr := r.Threads.Watch(ctx, id, "", 0)
	busy := r.Threads.Send(ctx, id, "busy")
	close(release)
	if watchErr != nil || batch.RunID != first || batch.Seq != 0 || batch.Gap {
		t.Errorf("watch during launch: %+v %v", batch, watchErr)
	}
	if !errors.Is(busy, harnesskit.ErrBusy) {
		t.Fatal(busy)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	wait := func(status string) core.Thread {
		t.Helper()
		var got core.Thread
		var err error
		for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(time.Millisecond * 10) {
			got, err = r.Threads.Get(ctx, id)
			if err == nil && got.Status == status {
				return got
			}
		}
		t.Fatal(status, got, err)
		return got
	}
	if got := wait("ready"); got.Reason != "rejected" {
		t.Fatal("missing async rejection", got)
	}
	if err := r.Threads.Send(ctx, id, "private input"); err != nil {
		t.Fatal(err)
	}
	p := wait("permission")
	for until := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		pending, err := r.Threads.Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 && pending[0].ID == id && len(pending[0].Permissions) > 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("missing pending approval", pending)
		}
	}
	if p.NativeTitle != "ACP title" || p.Title != "" {
		t.Fatal("missing ACP title", p)
	}
	manual := "Operator title"
	if _, err := r.Threads.Patch(ctx, core.ThreadPatch{ID: id, Title: &manual}); err != nil {
		t.Fatal(err)
	}
	if p.Reason != "" {
		t.Fatal("stale outcome after retry", p.Reason)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if active, err := r.Threads.Active(ctx, id, first); err != nil || !active {
		t.Fatal(err, active)
	}
	q := wait("permission")
	if q.Title != manual || q.NativeTitle != "ACP title" {
		t.Fatal("lost titles after restart", q)
	}
	if q.RunID != first || len(runs) != 0 || q.Permissions[0].PermissionID != p.Permissions[0].PermissionID {
		t.Fatal(q)
	}
	for _, err := range []error{r.Threads.SetArchived(ctx, id, true), r.Threads.Send(ctx, id, "busy"), r.Threads.Unload(ctx, id), r.Threads.Remove(ctx, id)} {
		if !errors.Is(err, harnesskit.ErrBusy) {
			t.Fatal(err)
		}
	}
	for _, stale := range [][2]string{{"other", q.RequestID}, {q.RunID, "other"}} {
		if err := r.Threads.CancelTurn(ctx, id, stale[0], stale[1]); !errors.Is(err, harnesskit.ErrBusy) {
			t.Fatal("canceled stale turn", err)
		}
	}
	if err := r.Threads.CancelTurn(ctx, id, q.RunID, q.RequestID); err != nil {
		t.Fatal(err)
	}
	wait("ready")
	if err := r.Threads.SetArchived(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if got := wait("ready"); got.ArchivedAt == "" || got.RunID != first {
		t.Fatal(got)
	}
	if err := r.Threads.Send(ctx, id, "blocked"); err == nil {
		t.Fatal("sent archived")
	}
	marker := filepath.Join(cwd, "paged-history")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	head, err := r.Threads.HistoryPage(ctx, id, "", "")
	if err != nil || head.Next == "" || len(head.Events) != 50 {
		t.Fatal("paged head", err)
	}
	if err := r.Threads.Unload(ctx, id); err != nil {
		t.Fatal(err)
	}
	if u := wait("unloaded"); u.NativeTitle != "ACP title" || u.Title != manual {
		t.Fatal("lost title after unload", u)
	}
	if _, err := r.Threads.HistoryPage(ctx, id, "", head.Next); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatal("cursor survived run change", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if got := wait("unloaded"); got.ArchivedAt == "" {
		t.Fatal("lost archive", got)
	}
	if _, err := r.Threads.History(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := r.Threads.SetArchived(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	empty := ""
	if u, err := r.Threads.Patch(ctx, core.ThreadPatch{ID: id, Title: &empty}); err != nil || u.Title != "" || u.NativeTitle != "ACP title" {
		t.Fatal("clear manual title", err, u)
	}
	trace := filepath.Join(cwd, "history-methods")
	if err := os.WriteFile(trace, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := r.Threads.HistoryForRun(ctx, id, first); !errors.Is(err, harnesskit.ErrBusy) || len(data) != 0 || len(runs) != 0 {
		t.Fatal("stale run read or launched a session", data, err)
	}
	if _, err := r.Threads.HistoryPage(ctx, id, first, ""); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal("paged stale run", err)
	}
	if methods, err := os.ReadFile(trace); err != nil || len(methods) != 0 {
		t.Fatal("stale run contacted harness", string(methods), err)
	}
	hold := filepath.Join(cwd, "hold-history")
	if err := os.WriteFile(hold, nil, 0600); err != nil {
		t.Fatal(err)
	}
	read := func() error {
		h, err := r.Threads.History(ctx, id)
		if err == nil && (len(h) != 1 || h[0].Text != "history") {
			return errors.New("missing shared history")
		}
		return err
	}
	go func() { result <- read() }()
	for until := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(trace)
		if strings.Contains(string(data), "session/load") {
			break
		}
		if time.Now().After(until) {
			t.Fatal("history did not reach ACP")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.Threads.Send(cancelled, id, "cancelled"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled while awaiting history: %v", err)
	}
	go func() { result <- read() }()
	go func() { _, err := r.Threads.Patch(ctx, core.ThreadPatch{ID: id, Title: &empty}); result <- err }()
	select {
	case err := <-result:
		t.Errorf("overtook active history: %v", err)
		result <- err
	case <-time.After(60 * time.Millisecond):
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := <-result; err != nil {
			t.Error(err)
		}
	}
	got, err := r.Threads.Get(ctx, id)
	if err != nil || got.RunID != "" || got.Status != "unloaded" || got.SessionID != "native" || len(runs) != 0 {
		t.Fatal(got, len(runs), err)
	}
	if methods, err := os.ReadFile(trace); err != nil || string(methods) != "initialize\nsession/load\n" {
		t.Fatal(string(methods), err)
	}
	if err := os.Remove(trace); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "lost"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Threads.Send(ctx, id, "never"); !errors.Is(err, harnesskit.ErrSessionLost) {
		t.Fatal(err)
	}
	if got := wait("lost"); got.SessionID != "native" {
		t.Fatal(got)
	}
	if err := r.Threads.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "volatile"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a, err = r.Threads.Create(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	id = a.ID
	if err := r.Threads.Send(ctx, id, "private"); err != nil {
		t.Fatal(err)
	}
	wait("permission")
	if err := r.Threads.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	wait("ready")
	if err := r.Threads.Unload(ctx, id); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := r.Threads.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func TestThreadIdleAndPrivacy(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	o.ThreadIdleTimeout = 250 * time.Millisecond
	closed := make(chan string, 1)
	release := make(chan struct{})
	o.FinishedThread = func(id, run string) {
		closed <- run
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	var records bytes.Buffer
	o.Logger = slog.New(slog.NewTextHandler(&records, nil))
	r := runtimeForIteration(t, o)
	events, unsubscribe := r.Events.Subscribe()
	defer unsubscribe()
	config := core.ThreadConfig{CWD: t.TempDir(), Harness: "opencode", PermissionMode: "default"}
	a, err := r.Threads.Create(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	config.Title = "private-title"
	if _, err = r.Threads.Update(ctx, a.ID, config); err != nil {
		t.Fatal(err)
	}
	if err = r.Threads.Send(ctx, a.ID, "private-prompt"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		got, err := r.Threads.Get(ctx, a.ID)
		return err == nil && got.Status == "permission" && len(got.Permissions) > 0
	})
	// A pending permission must survive the idle timeout.
	select {
	case run := <-closed:
		close(release)
		t.Fatal("idle shutdown while awaiting permission", run)
	case <-time.After(2 * o.ThreadIdleTimeout):
	}
	batch, err := r.Threads.Watch(ctx, a.ID, "", 0)
	if err != nil || len(batch.Events) != 3 || batch.Events[0].Kind != "started" || batch.Gap {
		t.Fatal(batch, err)
	}
	if err = r.Threads.Respond(ctx, a.ID, batch.Events[2].PermissionID, "deny"); err != nil {
		t.Fatal(err)
	}
	select {
	case run := <-closed:
		if run != batch.RunID {
			t.Fatal("wrong run")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("idle shim not released")
	}
	// The idle poll is still finishing the run. Only competing user calls are busy.
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	err = r.Threads.Unload(wait, a.ID)
	cancel()
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unload did not wait for poll", err)
	}
	if err := r.Threads.Unload(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	end, err := r.Threads.Watch(ctx, a.ID, batch.RunID, batch.Seq)
	if err != nil || !end.Gap || end.RunID != "" {
		t.Fatal(end, err)
	}
	unsubscribe()
	for e := range events {
		records.Write(e.Data)
	}
	if strings.Contains(records.String(), "private-") || strings.Contains(records.String(), "ACP title") {
		t.Fatal("conversation metadata in shared output")
	}
	raw, err := os.ReadFile(filepath.Join(o.BaseDir, "core.db"))
	if err != nil || bytes.Contains(raw, []byte("private-prompt")) || bytes.Contains(raw, []byte(batch.Events[2].PermissionID)) {
		t.Fatal("unexpected durable session data", err)
	}
}

func TestThreadCanReadHistory(t *testing.T) {
	var th core.Thread
	th.Harness, th.History = "codex", harnesskit.Unknown
	if th.CanReadHistory() {
		t.Fatal("missing session")
	}
	th.SessionID = "native"
	if !th.CanReadHistory() {
		t.Fatal("Codex can probe history without resuming")
	}
	th.Harness = "opencode"
	if th.CanReadHistory() {
		t.Fatal("ACP requires confirmed support")
	}
	th.Agent, th.ExecutionMode = "worker", "session"
	if !th.CanReadHistory() {
		t.Fatal("completed ACP agent threads can check support through iteration history")
	}
	th.RunID = "live"
	if th.CanReadHistory() {
		t.Fatal("the current ACP shim must confirm history support")
	}
	th.RunID, th.History = "", harnesskit.Unsupported
	if th.CanReadHistory() {
		t.Fatal("explicitly unsupported history")
	}
}

func TestThreadCodexHistory(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+o.RuntimeDir+":"+bin+":/bin:/usr/bin")
	leases := 0
	o.PrepareThread = func(context.Context, string, string, string) (string, error) {
		leases++
		return "http://127.0.0.1:1/secret/v1", nil
	}
	r := runtimeForIteration(t, o)
	a, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: t.TempDir(), Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Unload(ctx, a.ID)
	if err := r.Threads.Send(ctx, a.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		got, err := r.Threads.Get(ctx, a.ID)
		return err == nil && got.Reason == "completed"
	})
	waitTitle := func(name string) {
		t.Helper()
		awaitIteration(t, func() bool {
			page, err := r.Threads.SessionPage(ctx, core.ThreadPageParams{Query: name})
			return err == nil && len(page.Items) == 1 && page.Items[0].ID == a.ID && page.Items[0].NativeTitle == name
		})
	}
	waitTitle("Live project")
	if _, err := r.Threads.History(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	waitTitle("Renamed project")
	if err := r.Threads.Unload(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	h, err := r.Threads.History(ctx, a.ID)
	if err != nil || len(h) != 2 || h[0].Text != "t1" {
		t.Fatal(h, err)
	}
	got, err := r.Threads.Get(ctx, a.ID)
	if got.NativeTitle != "Archived project" || got.Title != "" {
		t.Fatal("missing offline name", got)
	}
	if err != nil || got.RunID != "" || got.Status != "unloaded" || leases != 1 {
		t.Fatal(got, leases, err)
	}
	// Restoring this binding must recheck the selected binary before a prompt.
	if err := os.WriteFile(filepath.Join(o.RuntimeDir, "codex"), []byte("#!/bin/sh\necho 'private-data 9.0.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	err = r.Threads.Send(ctx, a.ID, "private-prompt")
	if err == nil || !strings.Contains(err.Error(), "cannot verify proxy route") || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	got, err = r.Threads.Get(ctx, a.ID)
	if err != nil || got.RunID != "" || got.SessionID != "id1" || leases != 2 {
		t.Fatal(got, leases, err)
	}
}

func TestThreadSendIDLimit(t *testing.T) {
	r := runtimeForIteration(t, iterationOptions(t, "exit 1"))
	_, err := r.Threads.SendRequest(t.Context(), core.ThreadSend{ID: "missing", Text: "never", ClientRequestID: strings.Repeat("x", 129)})
	if !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestThreadSendCorrelation(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	th, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: t.TempDir(), Harness: "opencode", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, th.ID)
	send := func(id string) core.ThreadSendAck {
		t.Helper()
		ack, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "same", ClientRequestID: id})
		if err != nil {
			t.Error(err)
		}
		return ack
	}
	var cursor uint64
	read := func() harnesskit.Event {
		t.Helper()
		var batch core.ThreadBatch
		awaitIteration(t, func() bool {
			batch, err = r.Threads.Watch(ctx, th.ID, "", cursor)
			return err == nil && len(batch.Events) > 0 && batch.Events[len(batch.Events)-1].Kind == "permission"
		})
		cursor = batch.Seq
		if batch.Gap || len(batch.Events) != 4 {
			t.Fatal(batch)
		}
		user := batch.Events[1]
		if user.Kind != "user" || user.Text != "same" || user.SessionID != "native" || user.RequestID != batch.Events[3].RequestID {
			t.Fatal(batch)
		}
		return user
	}
	cancel := func() {
		t.Helper()
		if err := r.Threads.Cancel(ctx, th.ID); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool {
			current, err := r.Threads.Get(ctx, th.ID)
			return err == nil && current.Status == "ready"
		})
	}

	// Hold the first reply at the client boundary until the stream is read.
	replies := make(chan core.ThreadSendAck, 1)
	go func() { replies <- send("a") }()
	first := read()
	ack := <-replies
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "same", ClientRequestID: "busy"}); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	cancel()
	secondAck := send("b")
	second := read()
	cancel()
	if ack.ClientRequestID != "a" || first.ClientRequestID != "a" || secondAck.ClientRequestID != "b" || second.ClientRequestID != "b" || first.RequestID == second.RequestID {
		t.Fatal("wrong send correlation", ack, first, secondAck, second)
	}
}

func TestThreadCodexAutoTitle(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	o.PrepareThread = func(context.Context, string, string, string) (string, error) {
		return "http://127.0.0.1:1/secret/v1", nil
	}
	r := runtimeForIteration(t, o)
	for _, tc := range []struct {
		manual string
		attach bool
	}{{}, {manual: "Manual"}, {attach: true}} {
		manual := tc.manual
		a, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: t.TempDir(), Harness: "codex", Model: "auto-title", Title: manual})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Threads.Unload(ctx, a.ID)
		for i, text := range []string{"Как смазать цепь?", "Ещё вопрос"} {
			p := core.ThreadSend{ID: a.ID, Text: text, ClientRequestID: text}
			if tc.attach && i == 0 {
				batch, uploadErr := r.Threads.UploadAttachments(ctx, "alice", core.AttachmentUpload{
					ThreadID: a.ID, CWD: a.CWD, InstallationID: "daemon", PrincipalID: "alice",
					Files: []core.AttachmentFile{{Name: "private.log", Size: 3}},
				}, receiveAttachments)
				if uploadErr != nil {
					t.Fatal(uploadErr)
				}
				p.Text += "\n\n" + batch.Suffix
				_, err = r.Threads.SendAttachments(ctx, p, "alice", batch.BatchID)
			} else {
				_, err = r.Threads.SendRequest(ctx, p)
			}
			if err != nil {
				t.Fatal(err)
			}
			awaitIteration(t, func() bool {
				got, err := r.Threads.Get(ctx, a.ID)
				return err == nil && got.SessionID == "id1" && got.Reason == "completed" &&
					got.Title == manual && (manual != "" || got.NativeTitle == "Уход за велосипедом")
			})
		}
		data, err := os.ReadFile(filepath.Join(a.CWD, "title-requests"))
		if manual != "" {
			if !os.IsNotExist(err) {
				t.Fatal("generated a title for a named thread")
			}
		} else if err != nil || strings.Count(string(data), "Как смазать цепь?") != 1 || strings.Contains(string(data), "Ещё вопрос") || strings.Contains(string(data), "Attachments (") {
			t.Fatal(string(data), err)
		}
	}
}
