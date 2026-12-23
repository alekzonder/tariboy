package shim

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
