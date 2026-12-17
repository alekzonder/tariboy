package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
)

func TestMain(m *testing.M) {
	if os.Getenv("TARIBOY_TEST_RUN_TARIBOYD") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestDaemonEntry(t *testing.T) {
	t.Parallel()
	const mode = "--workflow-recorder"
	for _, tc := range []struct {
		args   []string
		exit   int
		output string
	}{
		{[]string{mode}, 2, "flag provided but not defined"},
		{[]string{"--help"}, 0, "Usage of tariboyd"},
		{[]string{"--version"}, 0, version.Version},
		{[]string{mode + "-other"}, 2, "flag provided but not defined"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()
			root := testutil.ShortDir(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], tc.args...)
			cmd.Env = []string{
				"TARIBOY_TEST_RUN_TARIBOYD=1", "HOME=" + root, "PATH=/usr/bin:/bin",
				"TARIBOY_BASE_DIR=" + filepath.Join(root, "base"), "TARIBOY_RUNTIME_DIR=" + filepath.Join(root, "runtime"),
				"TARIBOY_HTTP_ADDR=127.0.0.1:0", "TARIBOY_MODULES=off", "TARIBOY_ONBOARDING=off",
			}
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit {
				t.Errorf("got %v (%v), want exit %d", cmd.ProcessState, err, tc.exit)
			}
			if !strings.Contains(string(out), tc.output) || (tc.output == "" && len(out) != 0) {
				t.Errorf("unexpected output %q", out)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("unexpected daemon startup: %v, %v", entries, err)
			}
		})
	}
}

// A misplaced private module argument must not start a daemon.
func TestParseFlagsRejectsPositionals(t *testing.T) {
	for _, args := range [][]string{{"--", "--workflow-recorder"}, {"junk", "--workflow-recorder"}, {"junk"}} {
		if _, _, err := parseFlags(args); err == nil || err.Error() != "unexpected positional argument" {
			t.Errorf("parseFlags(%q) = %v, want generic usage error", args, err)
		}
	}
}

// resolveHTTPAddr is the whole point of keeping the deprecated alias: smoke runs
// pass `--web-addr ""` to DISABLE the listener, so "flag absent" and "flag set to
// empty" must stay distinguishable.
func TestResolveHTTPAddr(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"default", nil, "127.0.0.1:9990"},
		{"http-addr explicit", []string{"--http-addr", "127.0.0.1:9993"}, "127.0.0.1:9993"},
		{"http-addr empty disables", []string{"--http-addr", ""}, ""},
		{"deprecated alias", []string{"--web-addr", "127.0.0.1:9994"}, "127.0.0.1:9994"},
		{"deprecated alias empty disables", []string{"--web-addr", ""}, ""},
		{"http-addr wins over alias", []string{"--web-addr", "127.0.0.1:1", "--http-addr", "127.0.0.1:2"}, "127.0.0.1:2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := parseFlags(tc.args)
			if err != nil {
				t.Fatalf("parseFlags: %v", err)
			}
			if got.HTTPAddr != tc.want {
				t.Fatalf("HTTPAddr = %q, want %q", got.HTTPAddr, tc.want)
			}
		})
	}
}

func TestParseFlagsVersionSwitch(t *testing.T) {
	_, showVer, err := parseFlags([]string{"--version"})
	if err != nil || !showVer {
		t.Fatalf("parseFlags(--version) = showVer %v err %v", showVer, err)
	}
}

// -h/--help must stay a SUCCESS path. The flag package reports it as ErrHelp,
// and main translates that to exit 0 — exiting non-zero would break any wrapper
// that runs `tariboyd --help` as a liveness/health check.
func TestParseFlagsHelpIsErrHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		if _, _, err := parseFlags([]string{arg}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("parseFlags(%q) err = %v, want flag.ErrHelp", arg, err)
		}
	}
}

// An unknown flag stays a usage ERROR, distinct from the help path above.
func TestParseFlagsRejectsUnknownFlag(t *testing.T) {
	_, _, err := parseFlags([]string{"--nope"})
	if err == nil || errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseFlags(--nope) err = %v, want a non-help error", err)
	}
}

func TestParseFlagsModules(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{{nil, ""}, {[]string{"--modules=off"}, "off"}, {[]string{"--modules", "off"}, "off"}} {
		got, _, err := parseFlags(tc.args)
		if err != nil || got.Modules != tc.want {
			t.Fatalf("parseFlags(%v) = %q, %v; want %q", tc.args, got.Modules, err, tc.want)
		}
	}
	if _, _, err := parseFlags([]string{"--modules", "on"}); err == nil {
		t.Fatal("parseFlags accepted --modules on")
	}
}

func TestParseFlagsOnboarding(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{{nil, ""}, {[]string{"--onboarding", "off"}, "off"}, {[]string{"--onboarding=on"}, "on"}} {
		got, _, err := parseFlags(tc.args)
		if err != nil || got.Onboarding != tc.want {
			t.Fatalf("parseFlags(%v) = %q, %v; want %q", tc.args, got.Onboarding, err, tc.want)
		}
	}
	if _, _, err := parseFlags([]string{"--onboarding", "maybe"}); err == nil {
		t.Fatal("parseFlags accepted --onboarding maybe")
	}
}
