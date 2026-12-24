package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestCrashAfterAcceptanceCheckpointFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	// Fail the second atomic write only after the initial binding is durable.
	const script = `#!/usr/bin/env python3
import json,os,sys
if sys.argv[1:]==["--version"]: print("0.178.0"); sys.exit()
for line in sys.stdin:
 m=json.loads(line)
 def reply(**data): print(json.dumps(dict(id=m["id"],result=data)),flush=True)
 if m["method"]=="initialize": reply(userAgent="codex/0.178.0")
 if m["method"]=="thread/start": reply(thread=dict(id="id1"))
 if m["method"]=="turn/start":
  os.mkdir("binding.json.tmp")
  reply(turn=dict(id="t2"))
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(dir, "shim.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	cfg := SessionConfig{
		SessionTarget: SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(dir, "s")},
		Dir:           dir, Policy: "persistent", Prompt: "hello",
		Config: harnesskit.Config{CWD: dir, Harness: "codex", Mode: "session"},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "session")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	cmd.ExtraFiles = []*os.File{lock}
	cmd.Stdin = bytes.NewReader(data)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	accepted := waitFor(5*time.Second, func() bool {
		log, _ := os.ReadFile(filepath.Join(dir, "logs", "shim.log"))
		return strings.Contains(string(log), "could not save acceptance checkpoint")
	})
	killErr := cmd.Process.Kill()
	cmd.Wait()
	if !accepted || killErr != nil || cmd.ProcessState.ExitCode() != -1 {
		log, _ := os.ReadFile(filepath.Join(dir, "logs", "shim.log"))
		t.Fatalf("kill after acceptance: %v, %v, %s", killErr, cmd.ProcessState, log)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected result after crash: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(dir, "binding.json"))
	var binding IterationResult
	if err != nil || json.Unmarshal(data, &binding) != nil || binding.SessionID != "id1" || binding.Delivery != "pending" || binding.TurnID != "" {
		t.Fatalf("recovery binding: %s, %v", data, err)
	}
}

func TestIterationSessionReports(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		harness, model, prompt, delivery, reason string
		exit                                     int
	}{
		{"codex", "", "ok", "accepted", "completed", 0},
		{"codex", "gpt-6.2-terra", "ok", "accepted", "failed", -1},
		{"opencode", "", "ok", "accepted", "end_turn", 0},
		{"opencode", "", "reject", "rejected", "rejected", -1},
	} {
		t.Run(tc.harness+"/"+tc.reason, func(t *testing.T) {
			c := fixtureSession(t, tc.harness)
			c.Policy, c.Prompt, c.Config.Model = "persistent", tc.prompt, tc.model
			if err := os.Mkdir(filepath.Join(c.Dir, "logs"), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := runSession(ctx, c); err != nil {
				t.Fatal(err)
			}
			read := func(name string) IterationResult {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(c.Dir, name))
				if err != nil {
					t.Fatal(err)
				}
				var r IterationResult
				if err := json.Unmarshal(data, &r); err != nil {
					t.Fatal(err)
				}
				return r
			}
			r := read("result.json")
			if r.IterationID != c.Run || r.EndedAt == "" || r.Delivery != tc.delivery || r.TerminationReason != tc.reason || r.ExitCode != tc.exit {
				t.Fatalf("result = %+v", r)
			}
			b := read("binding.json")
			if b.SessionID == "" || b.SessionID != r.SessionID || b.IterationID != r.IterationID || b.EndedAt != "" {
				t.Fatalf("binding = %+v, result = %+v", b, r)
			}
			if tc.harness == "codex" && (b.TurnID != "t2" || b.Delivery != "accepted") {
				t.Fatalf("missing turn acceptance: %+v", b)
			}
			log, err := os.ReadFile(filepath.Join(c.Dir, "logs", "shim.log"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "failed" && (r.ErrorCode != "model_not_found" || !bytes.Contains(log, []byte(r.ErrorCode)) || bytes.Contains(log, []byte("private details"))) {
				t.Fatalf("unsafe or missing diagnostic: %+v %s", r, log)
			}
			if tc.reason == "end_turn" && !bytes.Contains(log, []byte("permission denied")) {
				t.Fatal("permission was not denied")
			}
		})
	}
}

type approvalHarness struct {
	harnesskit.Harness
	mode   string
	events chan harnesskit.Event
	answer string
}

func (h *approvalHarness) Events() <-chan harnesskit.Event { return h.events }
func (h *approvalHarness) Capabilities() harnesskit.Capabilities {
	return harnesskit.Capabilities{PermissionMode: h.mode}
}
func (h *approvalHarness) Status() harnesskit.Status {
	var st harnesskit.Status
	if h.answer == "" {
		st.RequestID = "turn"
		st.Permissions = []harnesskit.Event{{PermissionID: "perm"}}
	}
	return st
}
func (h *approvalHarness) Respond(id, choice string) error {
	h.answer = choice
	return nil
}

func TestIterationAskWaits(t *testing.T) {
	for _, mode := range []string{"ask", "auto-review"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				h := &approvalHarness{mode: mode, events: make(chan harnesskit.Event)}
				done := make(chan error, 1)
				go func() { done <- waitIterationTurn(h, dir, &IterationResult{}, &sessionLog{}) }()
				h.events <- harnesskit.Event{Kind: "permission", PermissionID: "perm"}
				synctest.Wait()
				answeredBeforeOperator := h.answer != ""
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s := sessionServer{h: h, iteration: ctx, cancelIteration: cancel}
				err := s.dispatch(SessionRequest{Method: "respond", Permission: "perm", Choice: "allow"}, &SessionReply{})
				if (err == nil) != (mode == "ask") {
					t.Fatal("wrong policy", err)
				}
				cancel()
				if err := s.dispatch(SessionRequest{Method: "respond", Permission: "perm", Choice: "allow"}, &SessionReply{}); err == nil {
					t.Fatal("accepted after cancellation")
				}
				close(h.events)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if mode == "ask" {
					if answeredBeforeOperator {
						t.Fatal("premature response")
					}
				} else if h.answer != "deny" {
					t.Fatal("auto-review failed to deny")
				}
			})
		})
	}
}
