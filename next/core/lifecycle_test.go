package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
)

func TestShutdownInterruptsPrepare(t *testing.T) {
	for _, mode := range []string{"manual", "automatic"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			o := iterationOptions(t, "exit 0")
			entered := make(chan struct{})
			canceled := make(chan struct{})
			release := make(chan struct{})
			o.Prepare = func(ctx context.Context, _ core.Agent, _ string) (map[string]string, error) {
				close(entered)
				select {
				case <-ctx.Done():
					close(canceled)
					<-release
				case <-release:
				}
				return nil, ctx.Err()
			}
			r := runtimeForIteration(t, o)
			defer close(release)
			if _, err := r.Images.Build(project(t, "hello"), "demo", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", IntervalSeconds: 60}); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			if mode == "manual" {
				go func() { _, err := r.Iterations.Start(ctx, "bob"); result <- err }()
			} else if err := r.Agents.Start(ctx, "bob"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("Prepare did not run")
			}
			until, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
			defer cancel()
			shutdown := make(chan error, 1)
			go func() { shutdown <- r.Shutdown(until) }()
			select {
			case err := <-shutdown:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("shutdown while Prepare blocked: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("Shutdown blocked behind Prepare")
			}
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("Prepare did not see cancellation")
			}
			release <- struct{}{}
			if err := r.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			if mode == "manual" {
				if err := <-result; !errors.Is(err, context.Canceled) {
					t.Fatalf("manual start: %v", err)
				}
			}
		})
	}
}

func TestRuntimeLoginPath(t *testing.T) {
	for _, mode := range []string{"probe", "fallback", "marked", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			o := iterationOptions(t, "echo \"$PATH\"; command -v tmail")
			shell := filepath.Join(o.RuntimeDir, "shell")
			script := "#!/bin/sh\necho x >> \"$HOME/probes\"\nPATH=/user-login/bin:/bin\neval \"$2\"\n"
			if mode == "fallback" {
				script = "#!/bin/sh\necho x >> \"$HOME/probes\"\nexit 1\n"
			}
			if err := os.WriteFile(shell, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", o.RuntimeDir)
			t.Setenv("SHELL", shell)
			t.Setenv("TARIBOY_BASE_DIR", o.BaseDir)
			t.Setenv("TARIBOY_RUNTIME_DIR", o.RuntimeDir)
			t.Setenv("TARIBOY_STUB_HARNESS", filepath.Join(o.RuntimeDir, "stub"))
			t.Setenv("TARIBOY_SHELL_ENV", "")
			t.Setenv("PATH", "/host/bin:/usr/bin:/bin")
			want := os.Getenv("PATH")
			count := 1
			if mode == "marked" {
				t.Setenv("TARIBOY_SHELL_ENV", "yes")
				count = 0
			}
			if mode == "explicit" {
				want = "/explicit/bin:/bin"
				o.Environment = append(o.Environment, "PATH="+want)
				count = 0
			} else {
				o.Environment = nil
			}
			if mode == "probe" {
				want = "/user-login/bin:/bin"
			}
			r := runtimeForIteration(t, o)
			it := launchIteration(t, r, false, 5)
			awaitIteration(t, func() bool {
				row, err := r.Iterations.Get(t.Context(), it.ID)
				return err == nil && row.Status != "running"
			})
			logs, err := r.Iterations.Logs(t.Context(), it.ID, "stdout")
			if err != nil || !strings.Contains(string(logs), ":"+want+"\n") || !strings.HasSuffix(string(logs), "/bin/tmail\n") {
				t.Fatal(string(logs), err)
			}
			probes, _ := os.ReadFile(filepath.Join(o.RuntimeDir, "probes"))
			if string(probes) != strings.Repeat("x\n", count) {
				t.Fatalf("unexpected probes %q", probes)
			}
			if os.Getenv("PATH") != "/host/bin:/usr/bin:/bin" {
				t.Fatal("host PATH changed")
			}
		})
	}
}
