package execution

import (
	"cmp"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "session" || os.Args[1] == shim.TmuxSupervisorMode) {
		if err := shim.Main(os.Args[1:]); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

func TestDetachedLaunch(t *testing.T) {
	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\ntrap '' TERM\ncat \"$1\"\nexec sleep 15\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := Spec{
		ShimBin: bin, Socket: filepath.Join(dir, "s"), IterationDir: dir, IterationID: "one",
		Agent: "a", CWD: dir, Harness: "stub", Mode: "exec", Prompt: "hello",
		Env: []string{
			"GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir),
			"TARIBOY_STUB_HARNESS=" + stub, "PATH=/bin:/usr/bin",
			"HOME=" + dir, "TARIBOY_BASE_DIR=" + dir, "TARIBOY_RUNTIME_DIR=" + dir,
		}, Deadline: time.Now().Add(10 * time.Second),
	}
	if err := Launch(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if ok, err := Active(s); err != nil || !ok {
		t.Fatalf("active %v %v", ok, err)
	}
	if err := Launch(t.Context(), s); err == nil {
		t.Fatal("duplicate launch")
	}
	until := time.Now().Add(5 * time.Second)
	for {
		out, _ := os.ReadFile(filepath.Join(dir, "logs", "harness.stdout.log"))
		if string(out) == "hello" {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("prompt %q", out)
		}
		time.Sleep(10 * time.Millisecond)
	}
	bad := s
	bad.IterationID = "two"
	if err := Cancel(t.Context(), bad); err == nil {
		t.Fatal("killed other iteration")
	}
	if st, err := Status(t.Context(), s); err != nil || st.IterationID != "one" || st.PID <= 0 {
		t.Fatalf("status %+v %v", st, err)
	}
	if err := Cancel(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	for {
		running, err := Active(s)
		if err != nil {
			t.Fatal(err)
		}
		if !running {
			break
		}
		if time.Now().After(until) {
			t.Fatal("failed to exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if res, err := Result(s); err != nil || res.ExitCode == 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if _, err := Result(bad); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("identity mismatch")
	}
	if err := Launch(t.Context(), s); err == nil {
		t.Fatal("replayed completed iteration")
	}
}

func TestPrivateTerminal(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	dir, err := os.MkdirTemp("/tmp", "term-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho \"$TMUX\" > location\nexec cat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := Spec{
		ShimBin: bin, Socket: filepath.Join(dir, "shim.sock"), IterationDir: dir, IterationID: "term",
		Agent: "a", CWD: dir, Harness: "stub", Mode: "tmux",
		Env: []string{
			"GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir),
			"TARIBOY_STUB_HARNESS=" + stub, "SHELL=/bin/sh", "PATH=" + os.Getenv("PATH"),
			"HOME=" + dir, "TMUX_TMPDIR=" + dir, "TARIBOY_BASE_DIR=" + dir, "TARIBOY_RUNTIME_DIR=" + dir,
		}, Deadline: time.Now().Add(10 * time.Second),
	}
	ctx := shim.WithPolicy(t.Context(), observe.Policy{Tracing: true})
	if err := Launch(ctx, s); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = Cancel(t.Context(), s)
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if active, _ := Active(s); !active {
				return
			}
		}
		t.Error("terminal still active")
	}()
	var socket string
	await(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, "location"))
		var ok bool
		socket, _, ok = strings.Cut(string(data), ",")
		return ok && socket != ""
	})
	if filepath.Base(socket) == "default" {
		t.Fatalf("used shared tmux server %s", socket)
	}
	first, err := Attach(s, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Read(make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c, err := Attach(s, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if err := Resize(t.Context(), s, 98, 27); err != nil {
			t.Fatal(err)
		}
		_, err = c.Read(make([]byte, 1024))
		c.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := Resize(t.Context(), s, 100, 30); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool {
		sizes, err := exec.Command("tmux", "-S", socket, "list-clients", "-F", "#{client_width}x#{client_height}").Output()
		return err == nil && strings.TrimSpace(string(sizes)) == "100x30"
	})
	if err := shim.Dial(s.Socket).SendKeys("no-id"); err == nil {
		t.Fatal("missing terminal identity")
	}
	wrong := s
	wrong.IterationID = "other"
	if _, err := Screen(wrong); err == nil {
		t.Fatal("wrong screen")
	}
	if err := Send(t.Context(), wrong, "other"); err == nil {
		t.Fatal("wrong terminal")
	}
	if err := SendKeys(t.Context(), s, nil); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatal("accepted empty key sequence", err)
	}
	const parent = "00-abcdef0123456789abcdef0123456789-1234567890123456-01"
	if err := SendKeys(observe.Extract(ctx, parent), s, []harnesskit.KeyItem{{Text: "literal Enter"}, {Key: "Enter"}}); err != nil {
		t.Fatal(err)
	}
	data := string(client(s).Drain())
	if strings.Contains(data, "literal Enter") || !strings.Contains(data, `"name":"shim.process.send","trace_id":"`+parent[3:35]) || !strings.Contains(data, `"parent_span_id":"`+parent[36:52]) {
		t.Fatalf("invalid input trace: %s", data)
	}
	await(t, func() bool {
		screen, err := Screen(s)
		return err == nil && strings.Count(screen, "literal Enter") >= 2
	})
}

func TestUserPathFallback(t *testing.T) {
	t.Setenv("PATH", "/inherited")
	t.Setenv("SHELL", "relative")
	if got := UserPath(t.Context()); got != "/inherited" {
		t.Fatalf("fallback = %q", got)
	}
	shell := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nPATH=/resolved; eval \"$2\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	if got := UserPath(t.Context()); got != "/resolved" {
		t.Fatalf("login path = %q", got)
	}
}

func TestIncompleteLaunch(t *testing.T) {
	t.Parallel()
	s := Spec{Mode: "session", IterationDir: t.TempDir(), IterationID: "one"}
	if err := Launch(t.Context(), s); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatalf("missing session policy: %v", err)
	}
	s.Idle = time.Minute
	if err := Launch(t.Context(), s); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatalf("incomplete session: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.IterationDir, "shim.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected lock after validation: %v", err)
	}
}

func TestIncompleteResult(t *testing.T) {
	s := Spec{IterationID: "one", IterationDir: t.TempDir()}
	path := filepath.Join(s.IterationDir, "result.json")
	if err := os.WriteFile(path, []byte(`{"iteration_id":"one","exit_code":0,"ended_at":"2026-01-02T03:04:05Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Result(s); err != nil || got.ExitCode != 0 {
		t.Fatalf("explicit success: %+v, %v", got, err)
	}
	for _, raw := range []string{
		`{"iteration_id":"one","ended_at":"2026-01-02T03:04:05Z"}`,
		`{"iteration_id":"one","exit_code":0}`,
		`{"iteration_id":"one","exit_code":0,"ended_at":"not a date"}`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Result(s); err == nil {
			t.Errorf("accepted incomplete result %s", raw)
		}
	}
}

func TestPrivateProcessResults(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		s := orphanSpec(t, interactive, `if [ "$1" = --help ]; then echo --config; exit; fi
case "$*" in *private-token*) exit 23;; esac
exit 1`)
		if err := os.Rename(filepath.Join(s.CWD, "stub"), filepath.Join(s.CWD, "codex")); err != nil {
			t.Fatal(err)
		}
		s.Harness = "codex"
		s.Env = append(s.Env, "PATH="+s.CWD+":"+os.Getenv("PATH"))
		s.ProxyURL = "http://127.0.0.1:1/private-token/v1"
		s.Prompt = "private-prompt"
		if err := Launch(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		await(t, func() bool { active, err := Active(s); return !active && err == nil })
		if res, err := Result(s); err != nil || res.ExitCode != 23 {
			t.Fatal(res, err)
		}
		data, err := os.ReadFile(filepath.Join(s.CWD, "logs", "shim.log"))
		if err != nil || strings.Contains(string(data), "private-") {
			t.Fatal("unexpected private output", err)
		}
	}
}

func TestLaunchFailureReleasesLock(t *testing.T) {
	s := orphanSpec(t, false, "exit 0")
	s.ShimBin = filepath.Join(s.CWD, "missing")
	if err := Launch(t.Context(), s); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("start missing shim: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.IterationDir, "shim.lock")); err != nil {
		t.Fatal(err)
	}
	if active, err := Active(s); err != nil || active {
		t.Fatalf("active after failed launch: %v, %v", active, err)
	}
}

func TestProxyMissingConfigFlag(t *testing.T) {
	s := orphanSpec(t, false, "echo private-version")
	if err := os.Rename(filepath.Join(s.CWD, "stub"), filepath.Join(s.CWD, "codex")); err != nil {
		t.Fatal(err)
	}
	s.Harness, s.ProxyURL = "codex", "http://127.0.0.1:1/private-token/v1"
	s.Env = append(s.Env, "PATH="+s.CWD+":"+os.Getenv("PATH"))
	err := Launch(t.Context(), s)
	if err == nil || !strings.Contains(err.Error(), "cannot verify proxy route") || strings.Contains(err.Error(), "private") {
		t.Fatalf("missing CLI option: %v", err)
	}
}

func TestForkLaunch(t *testing.T) {
	s := orphanSpec(t, false, `if [ "$1" = --version ]; then echo "codex-cli 0.178.0"; exit; fi
exec python3 -u -c '
import json,sys
for line in sys.stdin:
 m=json.loads(line)
 def reply(**data): print(json.dumps(dict(id=m["id"],result=data)))
 if m["method"]=="initialize": reply(userAgent="codex/0.178.0")
 elif m["method"]=="initialized": continue
 elif m["method"]=="thread/fork" and m["params"]["threadId"]=="source": reply(thread=dict(id="child"))
 elif m["method"]=="turn/start" and m["params"]["threadId"]=="child":
  assert json.load(open("binding.json"))["session_id"]=="child"
  reply(turn=dict(id="t2"))
  print(json.dumps(dict(method="turn/completed",params=dict(threadId="child",turn=dict(id="t2",status="completed")))))
 else: sys.exit(1)
'`)
	if err := os.Rename(filepath.Join(s.CWD, "stub"), filepath.Join(s.CWD, "codex")); err != nil {
		t.Fatal(err)
	}
	s.Env = append(s.Env, "PATH="+s.CWD+":"+os.Getenv("PATH"))
	s.Harness, s.Mode, s.SessionPolicy, s.ForkSessionID, s.Prompt = "codex", "session", "persistent", "source", "hello"
	if err := Launch(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { active, err := Active(s); return !active && err == nil })
	if res, err := Result(s); err != nil || res.SessionID != "child" || res.Delivery != "accepted" || res.ExitCode != 0 {
		t.Fatal(res, err)
	}
}
