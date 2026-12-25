package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) config.Config {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "local-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(dir, "base"))
	t.Setenv("TARIBOY_RUNTIME_DIR", dir)
	t.Setenv("PATH", dir)
	for _, name := range []string{"tariboyd", "tariboy-shim", "tariboy-mail"} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho \"$@\" >&2\nexit 2\n"), 0700))
	}
	return config.Config{Proxy: config.Proxy{Enabled: true}, BaseDir: os.Getenv("TARIBOY_BASE_DIR"), RuntimeDir: filepath.Join(dir, "runtime")}
}

func call(t *testing.T, c config.Config, command string) string {
	t.Helper()
	var b bytes.Buffer
	check(t, Run(t.Context(), c, nil, strings.Fields(command), true, &b))
	if !json.Valid(b.Bytes()) {
		t.Fatal(b.String())
	}
	return b.String()
}

func fails(t *testing.T, c config.Config, command, reason string) {
	t.Helper()
	err := Run(t.Context(), c, []string{"--proxy=false"}, strings.Fields(command), false, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("%s: expected %q, got %v", command, reason, err)
	}
}

func TestOffline(t *testing.T) {
	c := fixture(t)
	for command, want := range map[string]string{"paths": c.Socket(), "config show": c.BaseDir, "config validate": "valid", "daemon status": "stopped", "daemon stop": "stopped", "doctor": "stopped"} {
		if out := call(t, c, command); !strings.Contains(out, want) {
			t.Errorf("%s: %s", command, out)
		}
	}
	fails(t, c, "daemon logs", "daemon.log")
	for _, dir := range []string{c.RuntimeDir, c.BaseDir} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(dir, err)
		}
	}
	c.Listen = "127.0.0.1:0"
	c.TokenFile = filepath.Join(c.RuntimeDir, "missing")
	fails(t, c, "config validate", "missing")
}

func TestStartPreflight(t *testing.T) {
	c := fixture(t)
	check(t, os.Mkdir(c.BaseDir, 0700))
	path := filepath.Join(c.BaseDir, "old")
	check(t, os.WriteFile(path, nil, 0600))
	fails(t, c, "daemon start", "missing VERSION")
	files, err := os.ReadDir(c.BaseDir)
	check(t, err)
	if len(files) != 1 {
		t.Fatal(files)
	}
	check(t, os.Remove(path))
	fails(t, c, "daemon start", c.Log())
	data, err := os.ReadFile(c.Log())
	check(t, err)
	if len(data) != 0 {
		t.Fatal("child stderr reached structured log")
	}
	c.ShimBin = "missing"
	fails(t, c, "doctor", "missing")
	fails(t, c, "daemon restart", "missing")
}

func TestUncertainOwner(t *testing.T) {
	c := fixture(t)
	check(t, os.Mkdir(c.RuntimeDir, 0700))
	check(t, os.Chmod(c.RuntimeDir, 0755))
	fails(t, c, "daemon status", "inaccessible")
	check(t, os.Chmod(c.RuntimeDir, 0700))
	check(t, os.Mkdir(c.BaseDir, 0700))
	check(t, os.WriteFile(filepath.Join(c.BaseDir, "VERSION"), []byte("2\n"), 0600))
	lock, err := os.Create(filepath.Join(c.BaseDir, "core.db.lock"))
	check(t, err)
	defer lock.Close()
	check(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	for _, verb := range []string{"start", "restart", "stop", "status"} {
		fails(t, c, "daemon "+verb, "unresponsive")
	}
	check(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Name: c.Socket(), Net: "unix"})
	check(t, err)
	socket.SetUnlinkOnClose(false)
	defer socket.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Run(ctx, c, nil, []string{"daemon", "start"}, false, &bytes.Buffer{}); err == nil {
		t.Fatal("started over hung socket")
	}
	check(t, socket.Close())
	check(t, os.WriteFile(c.PIDFile(), []byte("stale"), 0600))
	if out := call(t, c, "daemon status"); !strings.Contains(out, "stopped") {
		t.Fatal(out)
	}
}

func TestVerifyBeforeShutdown(t *testing.T) {
	c := fixture(t)
	check(t, os.Mkdir(c.RuntimeDir, 0700))
	l, err := net.Listen("unix", c.Socket())
	check(t, err)
	defer l.Close()
	var r rpckit.Registry
	type identity struct {
		PID      int    `json:"pid"`
		Version  string `json:"version"`
		Instance string `json:"instance"`
	}
	id := identity{os.Getpid(), "v1", "current"}
	check(t, rpckit.Register(&r, "daemon.status", func(context.Context, struct{}) (identity, error) { return id, nil }))
	stopped := make(chan string, 1)
	check(t, rpckit.Register(&r, "daemon.shutdown", func(_ context.Context, p struct {
		Instance string `json:"instance"`
	}) (bool, error) {
		stopped <- p.Instance
		l.Close()
		return true, nil
	}))
	server := http.Server{Handler: &r}
	defer server.Close()
	go server.Serve(l)
	for _, bad := range []identity{{id.PID, id.Version, "previous"}, {id.PID + 1, id.Version, id.Instance}} {
		data, err := json.Marshal(bad)
		check(t, err)
		check(t, os.WriteFile(c.PIDFile(), data, 0600))
		fails(t, c, "daemon stop", "identity")
	}
	c.MailBin = "tariboy-mail"
	data, err := json.Marshal(struct {
		identity
		Config string `json:"config_hash"`
	}{id, c.Fingerprint()})
	check(t, err)
	check(t, os.WriteFile(c.PIDFile(), data, 0600))
	original := os.Getenv("PATH")
	other := t.TempDir()
	check(t, os.WriteFile(filepath.Join(other, c.MailBin), []byte("#!/bin/sh\n"), 0700))
	t.Setenv("PATH", other+":"+original)
	d := managedDaemon{settings: c}
	if _, _, err := d.Status(t.Context()); err == nil || !strings.Contains(err.Error(), "configuration differs") {
		t.Errorf("changed mail helper accepted before shutdown: %v", err)
	}
	t.Setenv("PATH", original)
	_, _, err = d.Status(t.Context())
	check(t, err)
	if out := call(t, c, "daemon status"); !strings.Contains(out, "current") {
		t.Fatal(out)
	}
	check(t, os.Mkdir(c.BaseDir, 0700))
	check(t, os.WriteFile(filepath.Join(c.BaseDir, "VERSION"), []byte("2\n"), 0600))
	check(t, os.Symlink(c.RuntimeDir, filepath.Dir(c.Log())))
	fails(t, c, "daemon restart", "private directory")
	if len(stopped) > 0 {
		t.Fatal("shutdown before log preflight")
	}
	call(t, c, "daemon stop")
	select {
	case got := <-stopped:
		if got != id.Instance {
			t.Fatal(got)
		}
	default:
		t.Fatal("no shutdown")
	}
}

func TestUpdateArguments(t *testing.T) {
	for _, raw := range []string{"update --keep 3", "update 0.500.0", "update --force", "rollback latest", "_install 0.900.0", "update latest extra", "update --cleanup --keep 0", "update 0.900.1 --keep 2"} {
		if _, err := UpdateRequest(strings.Fields(raw)); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	req, err := UpdateRequest([]string{"update", "0.900.2", "--cleanup", "--keep", "2"})
	if err != nil || req.Version != "0.900.2" || !req.Cleanup || req.Keep != 2 {
		t.Fatal(req, err)
	}
	for _, raw := range []string{"update", "update latest"} {
		req, err := UpdateRequest(strings.Fields(raw))
		if err != nil || req.Version != "" || req.Keep != 5 {
			t.Fatal(req, err)
		}
	}
}

func TestRestartConfigMismatch(t *testing.T) {
	c := fixture(t)
	other := c
	other.Proxy.Enabled = !c.Proxy.Enabled
	if c.Fingerprint() == other.Fingerprint() {
		t.Fatal("changed proxy config matches")
	}
}

func TestUpdateChecksBeforeShutdown(t *testing.T) {
	fixture(t)
	c, err := config.Load(nil)
	check(t, err)
	d := managedDaemon{settings: c}
	d.last.PID = 1
	log, err := config.OpenLog(c)
	check(t, err)
	check(t, log.Close())
	check(t, os.Chmod(c.Log(), 0644))
	if err := d.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "private regular log") {
		t.Errorf("unsafe log: %v", err)
	}
	check(t, os.Chmod(c.Log(), 0600))
	check(t, os.Remove(filepath.Join(os.Getenv("PATH"), "tariboy-mail")))
	if err := d.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "tariboy-mail") {
		t.Errorf("missing helper: %v", err)
	}
}

func TestUpdatePreflight(t *testing.T) {
	fixture(t)
	c, err := config.Load(nil)
	check(t, err)
	var out bytes.Buffer
	c.ShimBin = "missing-shim"
	if err := Update(t.Context(), c, nil, install.Request{Cleanup: true}, true, &out); err == nil || !strings.Contains(err.Error(), "missing-shim") || out.Len() != 0 {
		t.Fatal("cleanup ignored missing helper", err)
	}
	unlock, err := install.Lock()
	check(t, err)
	unlock()
	d := managedDaemon{settings: c}
	if err := d.Start(t.Context(), "/missing"); err == nil || !strings.Contains(err.Error(), "launch settings changed") {
		t.Fatal("restart ignored changed launch settings", err)
	}
}

func TestProxyCredentials(t *testing.T) {
	c := fixture(t)
	c.Proxy.Enabled = true
	call(t, c, "config validate")
	c.Proxy.OpenAIKeyFile = "/nonexistent"
	fails(t, c, "config validate", "key file")
	c.Proxy = config.Proxy{Enabled: false}
	fails(t, c, "config validate", "proxy.enabled")
}

func TestShowAutomaticProxy(t *testing.T) {
	c := fixture(t)
	raw := call(t, c, "config show")
	var settings struct{ Proxy map[string]any }
	check(t, json.Unmarshal([]byte(raw), &settings))
	if settings.Proxy["transcript_bodies"] != false || settings.Proxy["enabled"] != nil || strings.Contains(raw, "_key_file") || settings.Proxy["input_per_million"] != nil {
		t.Fatal(raw)
	}
}
