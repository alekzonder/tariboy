package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/version"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestOffline(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TARIBOY_CONFIG", filepath.Join(home, "missing"))
	for input, want := range map[string]string{
		"version": version.Version, "--version": version.Version, "--json version": "\"version\"",
		"help update": "--cleanup", "rollback --help": "tariboy rollback",
		"help": "daemon start", "agent --help": "agent", "help module install": "install", "completion bash": "iteration",
		"help operation follow": "Ctrl+C", "help image build": "--detach",
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), strings.Fields(input), strings.NewReader(""), &out, &out); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%s: %s %v", input, &out, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}
func TestOptions(t *testing.T) {
	args := []string{"--base-dir", "/tmp/data", "--proxy=false", "agent", "list", "--watch", "--json"}
	o, err := parse(args)
	if err != nil || !o.machine || !o.watch || strings.Join(o.config, " ") != "--base-dir /tmp/data --proxy=false" || strings.Join(o.command, " ") != "agent list" {
		t.Fatal(o, err)
	}
}
func TestOfflineError(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("HOME", root)
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_RPC_URL", "")
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(root, "data"))
	t.Setenv("TARIBOY_RUNTIME_DIR", root)
	var out bytes.Buffer
	err = Run(t.Context(), []string{"agent", "list"}, strings.NewReader(""), &out, &out)
	if ExitCode(err) != 3 || !strings.Contains(err.Error(), "daemon start") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}

func TestVersionIsOnlyTopLevel(t *testing.T) {
	o, err := parse([]string{"agent", "remove", "--version"})
	if err == nil && strings.Join(o.command, " ") != "agent remove --version" {
		t.Fatal(o)
	}
}

func TestAliasAndHelp(t *testing.T) {
	for _, args := range [][]string{{"--version", "agent", "remove"}, {"module", "uninstall", "--version", "--purge"}} {
		if _, err := parse(args); err == nil {
			t.Error("allowed mixed version invocation", args)
		}
	}
	var out bytes.Buffer
	if err := helpFor(Builtins(nil), "iteration", &out); err != nil || !strings.Contains(out.String(), "attach") {
		t.Fatal(&out, err)
	}
}

func TestOfflineHelp(t *testing.T) {
	t.Setenv("TARIBOY_CONFIG", filepath.Join(t.TempDir(), "missing"))
	for _, path := range append(Builtins(nil).Paths(), "daemon", "image", "agent") {
		var out strings.Builder
		if err := Run(t.Context(), append(strings.Fields(path), "-h"), nil, &out, io.Discard); err != nil || !strings.Contains(out.String(), "Usage: tariboy "+path) || !strings.Contains(out.String(), "Examples:") {
			t.Errorf("%s: incomplete help: %v", path, err)
		}
	}
}
func TestUsageMatrix(t *testing.T) {
	t.Setenv("TARIBOY_CONFIG", filepath.Join(t.TempDir(), "missing"))
	for _, tc := range []struct{ args, want string }{
		{"image build .", "--name"},
		{"image build . -t https://ghcr.io/team/basic:v1", "without a URL scheme"},
		{"image build . --name https://ghcr.io/team/basic:v1", "without a URL scheme"},
		{"image build . -t one:a -t two:b", "same repository"},
		{"image build . -t demo:", "tag"},
		{"image build . -t demo@sha256:abc", "tag"},
		{"image build . -n demo:v1 -t v2", "--name"},
		{"image build . --name basic -t basic:dev", "plain tag"},
		{"image push demo:dev", "registry"},
		{"image push demo:dev ghcr.io/team/basic", "explicit tag"},
		{"image push ghcr.io/team/basic@sha256:abc", "tag"},
		{"image build . basic", "unexpected"},
		{"image build --source . . -n demo", "unexpected"},
		{"agent create demo --timeout-seconds no", "expected int"},
		{"imgae build", "Did you mean"},
		{"image biuld", "Did you mean"},
		{"image build . --nmae demo", "Did you mean"},
		{"daemon start --watch", "--watch"},
		{"agent list --detach", "does not support --detach"},
		{"rpc call x {", "expected json"},
		{"image build . -n a -n b", "duplicate"},
		{"rollback extra", "unexpected"},
		{"operation cleanup --older-than bad", "Usage: tariboy operation cleanup"},
		{"operation list --limit -1", "Usage: tariboy operation list"},
		{"operation list --before -1", "Usage: tariboy operation list"},
		{"operation logs 5 --limit -1", "Usage: tariboy operation logs"},
		{"operation logs 5 --after -1", "Usage: tariboy operation logs"},
		{"mail list --after -1", "Usage: tariboy mail list"},
	} {
		var out strings.Builder
		err := Run(t.Context(), append(strings.Fields(tc.args), "--json"), nil, &out, io.Discard)
		if ExitCode(err) != 2 || !json.Valid([]byte(err.Error())) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Usage: tariboy") || out.Len() != 0 {
			t.Errorf("%s: %v", tc.args, err)
		}
	}
}

func TestRawAndGlobalFlags(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		key, want string
	}{
		{[]string{"rpc", "--debug", "call", "--config", "missing", "demo.ping", "--", "{\"value\":\"--json\",\"separator\":\"--\"}"}, "params", `{"value":"--json","separator":"--"}`},
		{[]string{"image", "--base-dir", "/tmp/demo", "build", "-n", "sample", "--", "--json"}, "source", `"--json"`},
		{[]string{"image", "build", "--source=.", "-n", "sample", "-t", "a", "--tag", `["b","c"]`}, "tags", `["a","b","c"]`},
	} {
		o, err := parse(tc.args)
		if err != nil || o.machine {
			t.Fatal(o, err)
		}
		c := Builtins(nil)[strings.Join(o.command[:2], " ")].Definition
		p, err := c.Parse(o.command[2:])
		raw, _ := json.Marshal(p[tc.key])
		if err != nil || string(raw) != tc.want {
			t.Fatal(o, err, string(raw))
		}
	}
}

func TestCompletion(t *testing.T) {
	var buf strings.Builder
	if err := completion(Builtins(nil), &buf); err != nil {
		t.Fatal(err)
	}
	script := buf.String() + `
 COMP_WORDS=(tariboy --json image build --na)
 COMP_CWORD=4
 _tariboy
 printf '%s' "${COMPREPLY[@]}"
 `
	if got, err := exec.Command("bash", "-c", script).CombinedOutput(); err != nil || string(got) != "--name" {
		t.Fatal(string(got), err)
	}
}

func TestErrorEnvelope(t *testing.T) {
	rpc := &rpckit.Error{Code: -32000, Message: "private", Data: json.RawMessage(`{"error":{"code":"image.prompt_not_found","message":"Missing prompt","details":{"path":"./role.md","secret":"private"},"hint":"Create the file"},"request_id":"abc"}`)}
	for _, machine := range []bool{false, true} {
		err := execution(options{machine: machine}, rpc)
		if ExitCode(err) != 1 || json.Valid([]byte(err.Error())) != machine || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "Usage:") {
			t.Fatal(err)
		}
		for _, want := range []string{"./role.md", "Missing prompt", "Create the file", "abc", "image.prompt_not_found"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
		}
	}
	if ExitCode(nil) != 0 || ExitCode(context.Canceled) != 130 {
		t.Fatal("exit codes")
	}
}

func TestMachineHelp(t *testing.T) {
	t.Setenv("TARIBOY_CONFIG", filepath.Join(t.TempDir(), "missing"))
	for _, args := range []string{"--json help", "--json image", "--json help image build", "--json completion bash"} {
		var out strings.Builder
		if err := Run(t.Context(), strings.Fields(args), nil, &out, io.Discard); err != nil || !json.Valid([]byte(out.String())) {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestPrivateExecutionFailure(t *testing.T) {
	const private = "opaque-8841-private-path"
	t.Setenv("TARIBOY_CONFIG", filepath.Join(t.TempDir(), private))
	for _, args := range [][]string{{"paths"}, {"paths", "--json"}} {
		err := Run(t.Context(), args, nil, io.Discard, io.Discard)
		if ExitCode(err) != 1 || strings.Contains(err.Error(), private) || !strings.Contains(err.Error(), "configuration") {
			t.Errorf("%v", err)
		}
	}
	err := execution(options{}, errors.New(private))
	if strings.Contains(err.Error(), private) || !strings.Contains(err.Error(), "internal_error") {
		t.Fatal(err)
	}
}
func TestJSONInstallRequiresApproval(t *testing.T) {
	t.Setenv("TARIBOY_CONFIG", filepath.Join(t.TempDir(), "missing"))
	var out strings.Builder
	err := Run(t.Context(), []string{"module", "install", ".", "--json"}, nil, &out, io.Discard)
	if ExitCode(err) != 2 || out.Len() != 0 || !json.Valid([]byte(err.Error())) || !strings.Contains(err.Error(), "--approved") || !strings.Contains(err.Error(), "Required with --json") {
		t.Fatal(err)
	}
}

func TestMissingVersionWarning(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "legacy"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	err := execution(options{}, paths.EnsureFormat(base))
	if err == nil || strings.Contains(err.Error(), base) {
		t.Fatal(err)
	}
	for _, text := range []string{"missing VERSION", "back up", "manually remove", "destroys"} {
		if !strings.Contains(err.Error(), text) {
			t.Fatal(err)
		}
	}
}

func TestOperationFailure(t *testing.T) {
	for _, tc := range []struct{ status, data, want string }{
		{"interrupted", `{"code":"operation.interrupted","hint":"Inspect for published changes."}`, "Inspect for published changes"},
		{"failed", `{"error":{"code":"image.prompt_not_found","message":"Missing prompt"},"request_id":"abc"}`, "Missing prompt"},
		{"canceled", "", "operation.canceled"},
	} {
		failure := new(remote.OperationError)
		failure.Operation.Status = tc.status
		failure.Operation.ID = 42
		failure.Operation.Diagnostic = json.RawMessage(tc.data)
		err := execution(options{machine: true}, failure)
		if !json.Valid([]byte(err.Error())) || !strings.Contains(err.Error(), `"operation_id":42`) || !strings.Contains(err.Error(), tc.want) {
			t.Error(err)
		}
		if tc.status == "failed" && !strings.Contains(err.Error(), `"request_id":"abc"`) {
			t.Fatal(err)
		}
		failure.Cause = context.Canceled
		if err := execution(options{}, failure); ExitCode(err) != 130 || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "operation logs 42") {
			t.Error(err)
		}
	}
}

func TestInvalidRPCParams(t *testing.T) {
	r := new(rpckit.Registry)
	r.SetFallback(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, &rpckit.Error{Code: -32602, Message: "private", Data: json.RawMessage(`{"error":{"code":"private","message":"private"}}`)}
	})
	s := httptest.NewServer(r)
	defer s.Close()
	t.Setenv("TARIBOY_RPC_URL", s.URL+"/rpc")
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Run(t.Context(), []string{"agent", "list", "--token-file", token}, nil, io.Discard, io.Discard)
	if ExitCode(err) != 2 || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "Usage: tariboy agent list") {
		t.Fatal(err)
	}
}

func TestLocalOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for args, want := range map[string]string{"config validate": "Valid  true\n", "--json -v config validate": "{\"valid\":true}\n"} {
		var out bytes.Buffer
		if err := Run(t.Context(), strings.Fields(args), nil, &out, io.Discard); err != nil || out.String() != want {
			t.Error(args, err, out.String())
		}
	}
}

func TestLogoutUnconfirmed(t *testing.T) {
	warning := dk.New("logout_unconfirmed", "Local session removed. Server revocation unconfirmed.").WithCause(&net.OpError{Op: "dial", Err: errors.New("private")})
	for _, machine := range []bool{false, true} {
		err := execution(options{machine: machine}, warning)
		if ExitCode(err) != 3 || !strings.Contains(err.Error(), warning.Code) || !strings.Contains(err.Error(), warning.Message) || strings.Contains(err.Error(), "private") {
			t.Errorf("machine=%v: %v", machine, err)
		}
	}
}

func TestVersionOneWarning(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "VERSION"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err := execution(options{}, paths.EnsureFormat(base))
	if err == nil || !strings.Contains(err.Error(), "VERSION 2") || strings.Contains(err.Error(), base) {
		t.Fatal(err)
	}
}

func TestImageReferences(t *testing.T) {
	const repo = "ghcr.io/alekzonder/tariboy/basic"
	const ref = repo + ":0.1"
	commands := Builtins(nil)
	for _, tc := range []struct {
		command, args, want string
	}{
		{"image build", ". -t " + ref, `{"name":"` + repo + `","source":".","tags":["0.1"]}`},
		{"image build", "-t basic . --no-cache", `{"name":"basic","no_cache":true,"source":".","tags":["latest"]}`},
		{"image build", ". --tag localhost:5000/basic:dev -t localhost:5000/basic:latest", `{"name":"localhost:5000/basic","source":".","tags":["dev","latest"]}`},
		{"image build", ". --name " + ref, `{"name":"` + repo + `","source":".","tags":["0.1"]}`},
		{"image build", ". --name basic -t dev -t stable", `{"name":"basic","source":".","tags":["dev","stable"]}`},
		{"image push", ref, `{"ref":"` + ref + `","target":"` + ref + `"}`},
		{"image push", "localhost:5000/basic", `{"ref":"localhost:5000/basic","target":"localhost:5000/basic:latest"}`},
		{"image push", "basic:dev " + ref, `{"ref":"basic:dev","target":"` + ref + `"}`},
	} {
		t.Run(tc.command+" "+tc.args, func(t *testing.T) {
			p, err := commands[tc.command].Definition.Parse(strings.Fields(tc.args))
			if err == nil {
				err = prepareArgs(tc.command, p)
			}
			raw, _ := json.Marshal(p)
			if err != nil || string(raw) != tc.want {
				t.Fatalf("got %s, %v; want %s", raw, err, tc.want)
			}
		})
	}
}
