package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func agentFiles(t *testing.T, harness string) (*core.Runtime, core.AttachmentUpload) {
	t.Helper()
	return agentFilesWithOptions(t, harness, iterationOptions(t, "exit 1"))
}

func agentFilesWithOptions(t *testing.T, harness string, o core.Options) (*core.Runtime, core.AttachmentUpload) {
	t.Helper()
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin", "COMPLETE_TURN=1")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if _, err := r.Agents.Create(t.Context(), core.AgentConfig{Name: "bob", Image: "demo", Harness: harness, PermissionMode: "default", CWD: cwd, SessionPolicy: "persistent", TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	return r, core.AttachmentUpload{ThreadID: "agent/bob", CWD: cwd, InstallationID: "daemon", PrincipalID: "alice", Files: []core.AttachmentFile{{Name: "agent.log", Size: 3}}}
}

func TestAgentUploadsFailedLaunch(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	shim := filepath.Join(t.TempDir(), "shim")
	if err := os.Symlink(o.ShimBin, shim); err != nil {
		t.Fatal(err)
	}
	o.ShimBin = shim
	r, m := agentFilesWithOptions(t, "codex", o)
	if err := os.Remove(shim); err != nil {
		t.Fatal(err)
	}
	batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	file := core.AgentAttachment{PrincipalID: "alice", BatchID: batch.BatchID}
	it, err := r.Iterations.StartAgent(ctx, "bob", batch.Suffix, "", nil, false, file)
	if !errors.Is(err, os.ErrNotExist) || it.Status != "failed" {
		t.Fatal(it, err)
	}
	if _, err := os.Stat(batch.Files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("attachment retained after failed shim launch", err)
	}
}

func TestAgentUploads(t *testing.T) {
	ctx := t.Context()
	r, m := agentFiles(t, "opencode")
	if err := os.WriteFile(filepath.Join(m.CWD, "mode"), []byte("steer"), 0600); err != nil {
		t.Fatal(err)
	}
	batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartAgent(ctx, "bob", batch.Suffix, "", nil, false, core.AgentAttachment{PrincipalID: "alice", BatchID: batch.BatchID})
	if err != nil {
		t.Fatal(err)
	}
	var live core.Thread
	awaitIteration(t, func() bool { live, _ = r.Threads.Get(ctx, it.ThreadID); return live.RequestID != "" })
	data, err := os.ReadFile(filepath.Join(m.CWD, it.ID))
	if err != nil || !strings.Contains(string(data), batch.Suffix) {
		t.Fatal(err, string(data))
	}
	m.ThreadID = it.ThreadID
	follow, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	p := core.ThreadSend{ID: it.ThreadID, RunID: "stale", RequestID: live.RequestID, Text: follow.Suffix, ClientRequestID: "follow"}
	if _, err = r.Threads.SendAttachments(ctx, p, "alice", follow.BatchID); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	p.RunID = it.ID
	if ack, err := r.Threads.SendAttachments(ctx, p, "alice", follow.BatchID); err != nil || ack.ClientRequestID != "follow" {
		t.Fatal(ack, err)
	}
	awaitIteration(t, func() bool { done, _ := r.Iterations.Get(ctx, it.ID); return done.Status == "completed" })
	info, err := r.Threads.AttachmentInfo(ctx, it.ThreadID, []string{batch.BatchID, follow.BatchID})
	if err != nil || len(info) != 2 {
		t.Fatal(info, err)
	}
	if err = r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(batch.Files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("agent files leaked", err)
	}
}

func TestAgentFileDestinations(t *testing.T) {
	ctx := t.Context()
	r, m := agentFiles(t, "codex")
	done := func(id string) {
		t.Helper()
		awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, id); return row.Status == "completed" })
	}
	first, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	done(first.ID)
	upload := func() core.AttachmentBatch {
		t.Helper()
		batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
		if err != nil {
			t.Fatal(err)
		}
		return batch
	}
	batch := upload()
	file := core.AgentAttachment{PrincipalID: "alice", BatchID: batch.BatchID}
	if _, err = r.Iterations.StartAgent(ctx, "bob", batch.Suffix, "", nil, true, file); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal("missing destination guard", err)
	}
	if _, err = r.Iterations.StartAgent(ctx, "bob", "missing suffix", first.ThreadID, nil, true, file); !errors.Is(err, core.ErrAttachmentInvalid) {
		t.Fatal(err)
	}
	file.PrincipalID = "other"
	if _, err = r.Iterations.StartAgent(ctx, "bob", batch.Suffix, first.ThreadID, nil, true, file); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal(err)
	}
	if rows, err := r.Iterations.List(ctx, "bob"); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	file.PrincipalID = "alice"
	if err = os.WriteFile(filepath.Join(m.CWD, "session-id"), []byte("id2"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := r.Iterations.StartAgent(ctx, "bob", "inspect\n\n"+batch.Suffix, first.ThreadID, nil, true, file)
	if err != nil || next.ThreadID == first.ThreadID || next.SessionID != "" {
		t.Fatal(next, err)
	}
	done(next.ID)
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil || a.CurrentThreadID != next.ThreadID || a.SessionID != "id2" {
		t.Fatal(a, err)
	}
	if _, err := r.Threads.ForkWithAttachments(ctx, first.ThreadID, batch.Suffix, file); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal("reused a bound batch", err)
	}
	forkFiles := upload()
	file.BatchID = forkFiles.BatchID
	fork, err := r.Threads.ForkWithAttachments(ctx, first.ThreadID, forkFiles.Suffix, file)
	if err != nil {
		t.Fatal(err)
	}
	done(fork.IterationID)
	for id, want := range map[string]string{first.ThreadID: "", next.ThreadID: batch.BatchID, fork.ID: forkFiles.BatchID} {
		info, err := r.Threads.AttachmentInfo(ctx, id, []string{batch.BatchID, forkFiles.BatchID})
		if err != nil || want == "" && len(info) != 0 || want != "" && (len(info) != 1 || info[0].BatchID != want) {
			t.Fatal(id, info, err)
		}
	}
	stale := upload()
	if err = r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(stale.Files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale upload survived removal", err)
	}
}

func TestAgentUploadsDefaultDirectory(t *testing.T) {
	ctx := t.Context()
	r, m := agentFiles(t, "codex")
	m.CWD = ""
	if _, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments); !errors.Is(err, core.ErrAttachmentConflict) {
		t.Fatal("missing explicit directory guard", err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "auto", Image: "demo", Harness: "codex", PermissionMode: "default", TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	m.ThreadID = "agent/auto"
	batch, err := r.Threads.UploadAttachments(ctx, "alice", m, receiveAttachments)
	if err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartAgent(ctx, "auto", batch.Suffix, "", nil, true, core.AgentAttachment{PrincipalID: "alice", BatchID: batch.BatchID})
	if err != nil || it.CWD == "" {
		t.Fatal(it, err)
	}
	awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, it.ID); return row.Status == "completed" })
}

func TestNewAgentThreadKeepsBindingUntilAccepted(t *testing.T) {
	ctx := t.Context()
	r, m := agentFiles(t, "opencode")
	first, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, first.ID); return row.Status == "completed" })
	if err := os.WriteFile(filepath.Join(m.CWD, "session-id"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"reject", "unknown"} {
		if err := os.WriteFile(filepath.Join(m.CWD, "mode"), []byte(mode), 0600); err != nil {
			t.Fatal(err)
		}
		it, err := r.Iterations.StartAgent(ctx, "bob", "start", first.ThreadID, nil, true, core.AgentAttachment{})
		if err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, it.ID); return row.Status == "failed" })
		a, err := r.Agents.Get(ctx, "bob")
		if err != nil || a.SessionID != "native" || a.CurrentThreadID != first.ThreadID || a.ResetRequired != (mode == "unknown") {
			t.Fatal(mode, a, err)
		}
	}
}
