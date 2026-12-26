package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func threadPreferencesEnv(t *testing.T) config.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(home, "data"))
	t.Setenv("TARIBOY_RUNTIME_DIR", filepath.Join(home, "run"))
	return config.Config{
		Mode: "local", Context: "local",
		BaseDir: os.Getenv("TARIBOY_BASE_DIR"), RuntimeDir: os.Getenv("TARIBOY_RUNTIME_DIR"),
	}
}

func threadPreferencesServer(t *testing.T, cfg config.Config, identity func() (api.OperatorIdentity, error)) config.Config {
	t.Helper()
	return threadRPC(t, cfg, func(method string, params json.RawMessage) (any, error) {
		if method != "daemon.identity" || string(params) != "{}" {
			t.Errorf("unexpected RPC %s %s", method, params)
		}
		return identity()
	})
}

func threadRPC(t *testing.T, cfg config.Config, call func(string, json.RawMessage) (any, error)) config.Config {
	t.Helper()
	var reg rpckit.Registry
	reg.SetFallback(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return call(method, params)
	})
	proof, err := config.NewProof(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := http.NewServeMux()
	h.Handle("/proof", config.AdminProof(proof))
	h.Handle("/rpc", &reg)
	srv := httptest.NewServer(withCoreContract(h))
	t.Cleanup(srv.Close)
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	cfg.Listen = srv.Listener.Addr().String()
	return cfg
}

func verifiedThreadPreferences(t *testing.T) config.Config {
	t.Helper()
	return threadPreferencesServer(t, threadPreferencesEnv(t), func() (api.OperatorIdentity, error) {
		return api.OperatorIdentity{InstallationID: "one", PrincipalID: "alice"}, nil
	})
}

func readThreadPreferences(t *testing.T, cfg config.Config) threadPreferences {
	t.Helper()
	prefs, err := loadThreadPreferences(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return prefs
}

func acceptThreadPreference(t *testing.T, prefs *threadPreferences, harness, field, value string) {
	t.Helper()
	if err := prefs.accept(harness, field, value); err != nil {
		t.Fatal(err)
	}
}

func TestThreadPreferencesRestart(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "effort", "high")
	acceptThreadPreference(t, &prefs, "claude", "permission_mode", "default")
	acceptThreadPreference(t, &prefs, "codex", "model", "custom-v2")

	got := readThreadPreferences(t, cfg)
	if got.LastHarness != "codex" || got.Harnesses["codex"] != (harnessDefaults{Model: "custom-v2", Effort: "high"}) ||
		got.Harnesses["claude"].PermissionMode != "default" {
		t.Fatalf("choices did not survive restart: %+v", got)
	}
	for path, mode := range map[string]os.FileMode{got.path: 0600, filepath.Dir(got.path): 0700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("expected private storage mode %o, got %v, %v", mode, info, err)
		}
	}

	acceptThreadPreference(t, &got, "codex", "effort", "")
	acceptThreadPreference(t, &got, "claude", "harness", "claude")
	got = readThreadPreferences(t, cfg)
	if got.LastHarness != "claude" || got.Harnesses["codex"] != (harnessDefaults{Model: "custom-v2"}) ||
		got.Harnesses["claude"].PermissionMode != "default" {
		t.Fatalf("clear or harness selection changed unrelated preferences: %+v", got)
	}
}

func TestThreadPreferencesPreloadedWrites(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	first := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &first, "codex", "permission_mode", "full-access")
	second := readThreadPreferences(t, cfg)

	acceptThreadPreference(t, &first, "codex", "permission_mode", "")
	acceptThreadPreference(t, &first, "claude", "model", "custom")
	acceptThreadPreference(t, &second, "codex", "effort", "high")

	got := readThreadPreferences(t, cfg)
	if got.LastHarness != "codex" || got.Harnesses["codex"] != (harnessDefaults{Effort: "high"}) ||
		got.Harnesses["claude"].Model != "custom" {
		t.Fatalf("later write replaced previously saved choices: %+v", got)
	}
}

func TestThreadPreferencesRetryClear(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")
	restore := blockThreadPreferencesWrite(t, prefs.path)
	if err := prefs.accept("codex", "permission_mode", ""); err == nil || prefs.Harnesses["codex"].PermissionMode != "" {
		t.Fatal("failed save lost the clear in memory or went unreported")
	}
	restore()
	acceptThreadPreference(t, &prefs, "codex", "effort", "high")
	got := readThreadPreferences(t, cfg)
	if got.Harnesses["codex"] != (harnessDefaults{Effort: "high"}) {
		t.Fatalf("retry restored the cleared permission: %+v", got)
	}
}

func TestThreadPreferencesRetryDefault(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")
	restore := blockThreadPreferencesWrite(t, prefs.path)
	if err := prefs.accept("codex", "permission_mode", "default"); err == nil ||
		prefs.Harnesses["codex"].PermissionMode != "default" {
		t.Fatal("failed save lost the Default selection in memory or went unreported")
	}
	restore()

	acceptThreadPreference(t, &prefs, "codex", "effort", "high")
	got := readThreadPreferences(t, cfg)
	if got.Harnesses["codex"] != (harnessDefaults{Effort: "high", PermissionMode: "default"}) {
		t.Fatalf("later effort save lost the explicit Default selection: %+v", got)
	}
}

func TestThreadPreferencesRetryPreservesNewerPermission(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	first := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &first, "codex", "permission_mode", "full-access")
	second := readThreadPreferences(t, cfg)
	restore := blockThreadPreferencesWrite(t, first.path)
	if err := first.accept("codex", "permission_mode", "default"); err == nil {
		t.Fatal("expected save failure")
	}
	restore()
	acceptThreadPreference(t, &second, "codex", "permission_mode", "read-only")
	acceptThreadPreference(t, &first, "codex", "effort", "high")
	if got := readThreadPreferences(t, cfg).Harnesses["codex"]; got != (harnessDefaults{Effort: "high", PermissionMode: "read-only"}) {
		t.Fatalf("retry replaced the newer permission: %+v", got)
	}
	acceptThreadPreference(t, &first, "codex", "permission_mode", "default")
	if got := readThreadPreferences(t, cfg).Harnesses["codex"].PermissionMode; got != "default" {
		t.Fatal("new explicit selection ignored", got)
	}
}

func TestThreadPreferencesFailedGrant(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	first := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &first, "codex", "permission_mode", "default")
	second := readThreadPreferences(t, cfg)

	restore := blockThreadPreferencesWrite(t, first.path)
	if err := first.accept("codex", "permission_mode", "full-access"); err == nil ||
		first.Harnesses["codex"].PermissionMode != "full-access" {
		t.Fatal("failed save lost the explicit selection in memory or went unreported")
	}
	restore()

	acceptThreadPreference(t, &second, "codex", "permission_mode", "")
	acceptThreadPreference(t, &first, "codex", "effort", "high")
	if first.Harnesses["codex"].PermissionMode != "full-access" {
		t.Fatal("later effort save lost the explicit selection in memory")
	}
	got := readThreadPreferences(t, cfg)
	if got.Harnesses["codex"] != (harnessDefaults{Effort: "high"}) {
		t.Fatalf("later effort save replayed the failed grant: %+v", got)
	}
}

func blockThreadPreferencesWrite(t *testing.T, path string) func() {
	t.Helper()
	backup := path + ".backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestThreadPreferencesIsolation(t *testing.T) {
	cfg := threadPreferencesEnv(t)
	identity := make(chan api.OperatorIdentity, 1)
	cfg = threadPreferencesServer(t, cfg, func() (api.OperatorIdentity, error) {
		select {
		case id := <-identity:
			return id, nil
		default:
			return api.OperatorIdentity{}, errors.New("unexpected identity request")
		}
	})
	original := api.OperatorIdentity{InstallationID: "one", PrincipalID: "alice"}
	identity <- original
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")

	implicit := cfg
	implicit.Context = ""
	identity <- original
	if got := readThreadPreferences(t, implicit); got.path != prefs.path || got.LastHarness != "codex" {
		t.Fatal("implicit local context did not match explicit local context")
	}

	check := func(t *testing.T, other threadPreferences) {
		t.Helper()
		if other.path == "" || other.path == prefs.path || other.LastHarness != "" || len(other.Harnesses) != 0 {
			t.Fatalf("shared profile: %+v", other)
		}
	}
	t.Run("installation", func(t *testing.T) {
		identity <- api.OperatorIdentity{InstallationID: "two", PrincipalID: "alice"}
		check(t, readThreadPreferences(t, cfg))
	})
	t.Run("account", func(t *testing.T) {
		identity <- api.OperatorIdentity{InstallationID: "one", PrincipalID: "bob"}
		check(t, readThreadPreferences(t, cfg))
	})
	t.Run("context", func(t *testing.T) {
		root := cfg
		root.Context, root.AdminListen = "root", cfg.Listen
		t.Setenv("TARIBOY_ROOT_TOKEN_FILE", "")
		if err := config.SaveRoot(root, "fixture-root-token"); err != nil {
			t.Fatal(err)
		}
		identity <- original
		check(t, readThreadPreferences(t, root))
	})
	t.Run("target", func(t *testing.T) {
		other := threadPreferencesServer(t, cfg, func() (api.OperatorIdentity, error) { return original, nil })
		check(t, readThreadPreferences(t, other))
	})
}

func TestThreadPreferencesUnixTarget(t *testing.T) {
	cfg := threadPreferencesEnv(t)
	t.Setenv("TARIBOY_RPC_URL", "")
	// Keep the socket below the platform's Unix address length limit.
	dir, err := os.MkdirTemp("/tmp", "tb-prefs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dir) })
	cfg.RuntimeDir = dir
	listener, err := net.Listen("unix", cfg.Socket())
	if err != nil {
		t.Fatal(err)
	}
	var reg rpckit.Registry
	if err := api.RegisterIdentity(&reg); err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: withCoreContract(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reg.ServeHTTP(w, r.WithContext(api.WithIdentity(r.Context(), "one", "alice")))
	}))}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})

	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "harness", "codex")
	cfg.BaseDir = t.TempDir()
	other := readThreadPreferences(t, cfg)
	if other.path == "" || other.path == prefs.path || other.LastHarness != "" {
		t.Fatal("shared Unix base preferences")
	}
}

func TestThreadPreferencesFailure(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	dir := filepath.Dir(prefs.path)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadThreadPreferences(t.Context(), cfg)
	if err == nil || got.LastHarness != "" {
		t.Fatal("unreadable storage did not use editable defaults")
	}
	if err := got.accept("codex", "effort", "low"); err == nil || got.Harnesses["codex"].Effort != "low" {
		t.Fatal("write failure lost the in-memory edit or went unreported")
	}
}

func TestThreadPreferencesMalformed(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "harness", "codex")
	for _, raw := range []string{
		`{"lastHarness":"codex","harnesses":`,
		`{"lastHarness":"codex","harnesses":{"codex":{"permission_mode":"full-access","effort":[]}}}`,
		`{"lastHarness":"codex","harnesses":[]}`,
	} {
		if err := os.WriteFile(prefs.path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		got := readThreadPreferences(t, cfg)
		if got.LastHarness != "" || len(got.Harnesses) != 0 {
			t.Fatal("unsafe restore")
		}
		acceptThreadPreference(t, &got, "codex", "effort", "low")
	}
}

func TestThreadPreferencesUnsafeFile(t *testing.T) {
	for _, kind := range []string{"public", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			cfg := verifiedThreadPreferences(t)
			prefs := readThreadPreferences(t, cfg)
			acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")
			if kind == "public" {
				if err := os.Chmod(prefs.path, 0644); err != nil {
					t.Fatal(err)
				}
			} else {
				target := filepath.Join(t.TempDir(), "target.json")
				if err := os.Rename(prefs.path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, prefs.path); err != nil {
					t.Fatal(err)
				}
			}
			got, _ := loadThreadPreferences(t.Context(), cfg)
			if got.LastHarness != "" || len(got.Harnesses) != 0 {
				t.Fatal("unsafe restore")
			}
		})
	}
}

func TestThreadPreferencesUnverified(t *testing.T) {
	for _, tc := range []struct {
		name, installation, account string
		err                         error
	}{
		{name: "missing installation", installation: " ", account: "alice"},
		{name: "missing account", installation: "one", account: " "},
		{name: "RPC failure", err: errors.New("identity unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := threadPreferencesServer(t, threadPreferencesEnv(t), func() (api.OperatorIdentity, error) {
				return api.OperatorIdentity{InstallationID: tc.installation, PrincipalID: tc.account}, tc.err
			})
			prefs, err := loadThreadPreferences(t.Context(), cfg)
			if (err != nil) != (tc.err != nil) || prefs.LastHarness != "" || prefs.path != "" {
				t.Fatalf("unverified restore: %+v, %v", prefs, err)
			}
			acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")
			if prefs.Harnesses["codex"].PermissionMode != "full-access" {
				t.Fatal("unverified profile lost the in-memory edit")
			}
			configDir, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(configDir, "tariboy-next", "tui")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unverified disk access: %v", err)
			}
		})
	}
}

func TestThreadPreferencesFields(t *testing.T) {
	cfg := verifiedThreadPreferences(t)
	prefs := readThreadPreferences(t, cfg)
	acceptThreadPreference(t, &prefs, "codex", "model", "custom-v2")
	acceptThreadPreference(t, &prefs, "codex", "effort", "high")
	acceptThreadPreference(t, &prefs, "codex", "permission_mode", "default")
	acceptThreadPreference(t, &prefs, "codex", "effort", "")
	for field, value := range map[string]string{
		"address": cfg.Listen, "token": "token-secret", "cwd": "/private/project",
		"title": "private-title", "prompt": "private-prompt", "execution_mode": "session", "harness_options": "private-options",
	} {
		acceptThreadPreference(t, &prefs, "claude", field, value)
	}
	data, err := os.ReadFile(prefs.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{cfg.Listen, cfg.BaseDir, "token-secret", "/private/project", "private-title", "private-prompt", "execution_mode", "harness_options", "effort", "claude", "one", "alice"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal(forbidden)
		}
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil || len(got) != 2 || string(got["lastHarness"]) != `"codex"` || got["harnesses"] == nil {
		t.Fatalf("unexpected saved fields: %s (%v)", data, err)
	}
}

type threadFixture struct {
	cfg     config.Config
	account atomic.Value
	missing atomic.Bool
}

func newThreadFixture(t *testing.T) *threadFixture {
	s := &threadFixture{}
	dir, err := os.MkdirTemp("/tmp", "tb-form-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dir) })
	s.account.Store("alice")
	s.cfg = threadRPC(t, threadPreferencesEnv(t), func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "daemon.identity":
			return api.OperatorIdentity{InstallationID: "one", PrincipalID: s.account.Load().(string)}, nil
		case "core.harness.list":
			return []harnesskit.Capabilities{{Harness: "codex", Installed: !s.missing.Load()}, {Harness: "claude", Installed: true}}, nil
		case "core.harness.inspect":
			var in struct{ Name, Mode, CWD, Model string }
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, err
			}
			values := []string{"default", "ask", "full-access"}
			if in.Mode != "session" {
				values = []string{"default"}
			}
			if in.CWD == "/limited" || in.Model == "restricted" {
				values = []string{"ask"}
			}
			if in.Model == "small" || in.Model == "low-only" {
				return harnesskit.Capabilities{Harness: in.Name, Mode: in.Mode, Installed: true, Fields: map[string]harnesskit.Field{
					"permission_mode": {Values: values}, "model": {Support: harnesskit.Supported, Values: []string{"small", "low-only"}}, "effort": {Support: harnesskit.Supported, Values: []string{"low"}},
				}}, nil
			}
			return harnesskit.Capabilities{Harness: in.Name, Mode: in.Mode, Installed: in.Name != "codex" || !s.missing.Load(), Fields: map[string]harnesskit.Field{
				"permission_mode": {Values: values}, "model": {Values: []string{"listed"}},
			}}, nil
		}
		t.Errorf("unexpected RPC %s", method)
		return nil, errors.New("unexpected RPC")
	})
	t.Setenv("TARIBOY_LISTEN", s.cfg.Listen)
	t.Setenv("TARIBOY_RUNTIME_DIR", dir)
	t.Setenv("TARIBOY_ACCESS_MODE", "local")
	return s
}

func (s *threadFixture) workspace(t *testing.T) *workspace {
	m := navModel(t)
	m.config = s.cfg
	return m
}

func (s *threadFixture) seed(t *testing.T) threadPreferences {
	prefs := readThreadPreferences(t, s.cfg)
	acceptThreadPreference(t, &prefs, "codex", "model", "custom-v2")
	acceptThreadPreference(t, &prefs, "codex", "effort", "high")
	acceptThreadPreference(t, &prefs, "codex", "permission_mode", "full-access")
	return prefs
}

// Deliver asynchronous form results without running the activity clock.
func deliverThread(m *workspace, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			deliverThread(m, c)
		}
	case apply:
		_, next := m.Update(msg)
		deliverThread(m, next)
	}
}

func threadKeys(m *workspace, keys ...rune) {
	for _, k := range keys {
		_, cmd := m.Update(tea.KeyPressMsg{Code: k})
		deliverThread(m, cmd)
	}
}

func threadPick(t *testing.T, m *workspace, key, value string) {
	t.Helper()
	if m.top().form.def.Fields[m.top().cursor].Key != key {
		selectSetting(t, m, key)
	}
	threadKeys(m, tea.KeyF7)
	menu := m.top()
	for i, item := range menu.items {
		if item.label == value || item.detail == value || strings.HasSuffix(item.label, " · "+value) {
			menu.cursor = i
			threadKeys(m, tea.KeyEnter)
			return
		}
	}
	t.Fatalf("no %s choice %q in %s", key, value, m.View().Content)
}

func threadEnter(t *testing.T, m *workspace, key, value string) {
	t.Helper()
	if m.top().form.def.Fields[m.top().cursor].Key != key {
		selectSetting(t, m, key)
	}
	f := m.top().form
	f.input.SetValue(value)
	f.editing = true
	threadKeys(m, tea.KeyEnter)
}

func TestTUINewThreadRestore(t *testing.T) {
	s := newThreadFixture(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	threadPick(t, m, "harness", "codex")
	threadPick(t, m, "permission_mode", "full-access")
	threadEnter(t, m, "model", "custom-v2")
	threadEnter(t, m, "effort", "high")
	threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
	if m.top() != nil {
		t.Fatal("discard did not close the form")
	}
	for _, entry := range []string{"/new", "menu"} {
		t.Run(entry, func(t *testing.T) {
			m := s.workspace(t)
			if entry == "/new" {
				m.side = false
				typeKeys(m, "/new")
			} else {
				typeKeys(m, "n")
			}
			threadKeys(m, tea.KeyEnter)
			p := m.top()
			f := p.form
			if f.changed(p) || f.groupSummary(p, "Access") != "Full access" {
				t.Fatal(m.View().Content)
			}
			threadEnter(t, m, "cwd", "/another")
			if !f.validSettings(p) {
				t.Fatal(f.problem)
			}
			args := formArgs(m.commands["thread create"].Definition, f.initial, f.values)
			for _, want := range []string{"--harness=codex", "--model=custom-v2", "--effort=high", "--permission-mode=full-access", "--cwd=/another"} {
				if !slices.Contains(args, want) {
					t.Fatal(args)
				}
			}
		})
	}
}

func TestTUINewThreadClear(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	selectSetting(t, m, "model")
	typeKeys(m, "-cancel")
	threadKeys(m, tea.KeyEscape)
	threadEnter(t, m, "effort", "")
	m = s.workspace(t)
	threadKeys(m, tea.KeyF3)
	f := m.top().form
	if f.values["model"] != "custom-v2" || f.values["effort"] != "" {
		t.Fatal(f.values)
	}
	selectSetting(t, m, "model")
	typeKeys(m, "-typing")
	threadPick(t, m, "model", "listed")
	if readThreadPreferences(t, s.cfg).Harnesses["codex"].Model != "listed" {
		t.Fatal("F7 choice lost")
	}
}

func TestTUINewThreadSwitch(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	f := m.top().form
	threadPick(t, m, "harness", "claude")
	if f.values["model"] != "" || f.values["permission_mode"] != "" || f.values["effort"] != "" {
		t.Fatal(f.values)
	}
	threadEnter(t, m, "model", "other")
	threadEnter(t, m, "effort", "low")
	threadPick(t, m, "permission_mode", "default")
	threadPick(t, m, "harness", "codex")
	if f.values["model"] != "custom-v2" || f.values["permission_mode"] != "full-access" {
		t.Fatal(f.values)
	}
	threadEnter(t, m, "effort", "higher")
	m.finish(m.top(), nil, errors.New("rejected"))
	m = s.workspace(t)
	threadKeys(m, tea.KeyF3)
	f = m.top().form
	if f.values["effort"] != "higher" {
		t.Fatal(f.values)
	}
	threadPick(t, m, "harness", "claude")
	if f.values["model"] != "other" || f.values["effort"] != "low" || f.values["permission_mode"] != "default" {
		t.Fatal(f.values)
	}
}

func TestTUINewThreadUnsupported(t *testing.T) {
	for _, tc := range []struct{ key, value string }{{"execution_mode", "exec"}, {"cwd", "/limited"}, {"model", "restricted"}} {
		t.Run(tc.key, func(t *testing.T) {
			s := newThreadFixture(t)
			s.seed(t)
			m := s.workspace(t)
			threadKeys(m, tea.KeyF3)
			p := m.top()
			f := p.form
			if tc.key == "execution_mode" {
				threadPick(t, m, tc.key, tc.value)
			} else {
				threadEnter(t, m, tc.key, tc.value)
			}
			if f.values["permission_mode"] != "" || f.validSettings(p) {
				t.Fatal("policy silently replaced", f.values)
			}
			policy := "ask"
			if tc.key == "execution_mode" {
				policy = "default"
			}
			threadPick(t, m, "permission_mode", policy)
			if !f.validSettings(p) || f.values["permission_mode"] != policy {
				t.Fatal(f.problem, f.values)
			}
		})
	}
}

func TestTUINewThreadMissingHarness(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	s.missing.Store(true)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	f := m.top().form
	if f.values["harness"] == "codex" || f.values["model"] != "" || f.values["permission_mode"] != "" {
		t.Fatal(f.values)
	}
}

func TestTUINewThreadRequiresCompatibleHarness(t *testing.T) {
	for _, name := range []string{"", "stub"} {
		t.Run(name, func(t *testing.T) {
			s := newThreadFixture(t)
			m := s.workspace(t)
			deliverThread(m, m.form("thread create", map[string]string{"harness": name, "execution_mode": "session"}))
			p := m.top()
			f := p.form
			if f.validSettings(p) || f.def.Fields[p.cursor].Key != "harness" || !strings.Contains(f.problem, "Choose an installed harness") {
				t.Fatal(f.problem, f.def.Fields[p.cursor].Key)
			}
		})
	}
}

func TestTUINewThreadIsolation(t *testing.T) {
	s := newThreadFixture(t)
	prefs := s.seed(t)
	before, err := os.ReadFile(prefs.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"thread update", "thread fork", "agent create"} {
		m := s.workspace(t)
		deliverThread(m, m.form(key, map[string]string{"harness": "codex"}))
		if m.top().form.values["model"] != "" {
			t.Fatal(key)
		}
		if key != "thread fork" {
			threadEnter(t, m, "model", "edit")
		}
	}
	after, err := os.ReadFile(prefs.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("unrelated write", err)
	}
}

func pendingThreadRestore(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	var pending tea.Msg
	if cmd != nil {
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				if reply, ok := c().(apply); ok {
					pending = reply
				}
			}
		}
	}
	if pending == nil {
		t.Fatal("no asynchronous restore")
	}
	return pending
}

func TestTUINewThreadLateReply(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	pending := pendingThreadRestore(t, cmd)
	threadKeys(m, tea.KeyEscape)
	s.account.Store("bob")
	threadKeys(m, tea.KeyF3)
	next := m.top()
	_, cmd = m.Update(pending)
	deliverThread(m, cmd)
	if m.top() != next || next.form.values["permission_mode"] == "full-access" {
		t.Fatal("stale policy")
	}
}

func TestTUINewThreadPending(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	p := m.top()
	f := p.form
	selectSetting(t, m, "cwd")
	f.editing = true
	f.input.SetValue("/limited")
	_, stale := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if stale == nil || m.submit(p) != nil || m.busy {
		t.Fatal("unchecked policy submitted")
	}
	threadEnter(t, m, "cwd", "/allowed")
	deliverThread(m, stale)
	if !f.validSettings(p) || f.values["permission_mode"] != "full-access" {
		t.Fatal(f.values)
	}
	m.Update(listUpdate{data: errors.New("connection lost")})
	if f.values["permission_mode"] != "" || f.validSettings(p) {
		t.Fatal("disconnected form retained access")
	}
	s.account.Store("bob")
	_, cmd := m.Update(listUpdate{data: []sessionRow{}})
	deliverThread(m, cmd)
	if f.values["permission_mode"] != "" || f.values["model"] != "" {
		t.Fatal(f.values)
	}
}

func TestTUINewThreadEarlyEdit(t *testing.T) {
	s := newThreadFixture(t)
	prefs := s.seed(t)
	acceptThreadPreference(t, &prefs, "claude", "model", "other")
	m := s.workspace(t)
	cmd := m.form("thread create", map[string]string{"harness": "codex"})
	threadEnter(t, m, "model", "early")
	selectSetting(t, m, "effort")
	typeKeys(m, "typing")
	deliverThread(m, cmd)
	f := m.top().form
	if f.values["model"] != "early" || !f.editing || f.input.Value() != "typing" {
		t.Fatal(f.values, f.input.Value())
	}
	got := readThreadPreferences(t, s.cfg)
	if got.LastHarness != "codex" || got.Harnesses["codex"] != (harnessDefaults{"early", "high", "full-access"}) || got.Harnesses["claude"].Model != "other" {
		t.Fatal(got)
	}
}

func TestTUINewThreadMemory(t *testing.T) {
	for _, account := range []string{"", "alice"} {
		t.Run(account, func(t *testing.T) {
			s := newThreadFixture(t)
			s.account.Store(account)
			m := s.workspace(t)
			if account != "" {
				prefs := s.seed(t)
				threadKeys(m, tea.KeyF3)
				restore := blockThreadPreferencesWrite(t, prefs.path)
				defer restore()
			} else {
				threadKeys(m, tea.KeyF3)
				threadPick(t, m, "harness", "codex")
			}
			threadEnter(t, m, "model", "private-model")
			if account != "" && (!strings.Contains(m.notice, "save") || strings.Contains(m.notice, "private-model")) {
				t.Fatal(m.notice)
			}
			threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter, tea.KeyF3)
			if m.top().form.values["model"] != "private-model" {
				t.Fatal("lost in-memory choices")
			}
		})
	}
}

func TestTUINewThreadDisconnect(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	selectSetting(t, m, "model")
	typeKeys(m, "-private")
	m.Update(listUpdate{data: errors.New("connection lost")})
	s.account.Store("bob")
	_, cmd := m.Update(listUpdate{data: []sessionRow{}})
	deliverThread(m, cmd)
	f := m.top().form
	if f.values["permission_mode"] != "" || f.editing || f.input.Value() != "" {
		t.Fatal("old edit crossed connection")
	}
}

func TestTUINewThreadLatestPicker(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	threadKeys(m, tea.KeyF3)
	p := m.top()
	selectSetting(t, m, "cwd")
	p.form.input.SetValue("/limited")
	p.form.editing = true
	_, stale := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	selectSetting(t, m, "permission_mode")
	m.settingMenu(p, []byte(`{"Harness":"codex","Mode":"session","Installed":true,"Fields":{"permission_mode":{"Values":["default"]}}}`))
	threadKeys(m, tea.KeyEnter)
	deliverThread(m, stale)
	if p.form.values["permission_mode"] != "default" || !p.form.validSettings(p) {
		t.Fatal("older permission check won", p.form.values)
	}
}

func TestTUINewThreadDisconnectPrefill(t *testing.T) {
	s := newThreadFixture(t)
	m := s.workspace(t)
	deliverThread(m, m.form("thread create", map[string]string{"harness": "codex", "permission_mode": "full-access"}))
	m.Update(listUpdate{data: errors.New("connection lost")})
	s.account.Store("bob")
	_, cmd := m.Update(listUpdate{data: []sessionRow{}})
	deliverThread(m, cmd)
	if m.top().form.values["permission_mode"] != "" {
		t.Fatal("old prefill crossed connection")
	}
}

func TestTUINewThreadEarlyModel(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	threadEnter(t, m, "model", "early")
	threadEnter(t, m, "effort", "low")
	threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
	deliverThread(m, cmd)
	if got := readThreadPreferences(t, s.cfg).Harnesses["codex"]; got.Model != "early" || got.Effort != "low" || m.top() != nil {
		t.Fatal(got)
	}
}

func TestTUINewThreadDiscardedWarning(t *testing.T) {
	for _, name := range []string{"codex", "", "lookup only"} {
		t.Run(name, func(t *testing.T) {
			s := newThreadFixture(t)
			prefs := s.seed(t)
			m := s.workspace(t)
			var defaults map[string]string
			if name == "codex" {
				defaults = map[string]string{"harness": name}
			}
			cmd := m.form("thread create", defaults)
			want := "could not save thread preferences"
			if name == "lookup only" {
				defer blockThreadPreferencesWrite(t, prefs.path)()
				want = "active notice"
			}
			pending := pendingThreadRestore(t, cmd)
			if name != "lookup only" {
				threadEnter(t, m, "model", "private-model")
				defer blockThreadPreferencesWrite(t, prefs.path)()
				threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
			} else {
				threadKeys(m, tea.KeyEscape)
			}
			if m.top() != nil {
				t.Fatal("form still open")
			}
			m.notice = "active notice"
			_, cmd = m.Update(pending)
			deliverThread(m, cmd)
			if m.notice != want {
				t.Fatalf("notice = %q, want %q", m.notice, want)
			}
		})
	}
}

func TestTUINewThreadReverseReplies(t *testing.T) {
	s := newThreadFixture(t)
	m := s.workspace(t)
	first := pendingThreadRestore(t, m.form("thread create", map[string]string{"harness": "codex"}))
	threadEnter(t, m, "model", "early")
	threadPick(t, m, "permission_mode", "full-access")
	threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
	second := pendingThreadRestore(t, m.form("thread create", map[string]string{"harness": "codex"}))
	threadPick(t, m, "permission_mode", "ask")
	threadPick(t, m, "harness", "claude")
	threadKeys(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
	for _, msg := range []tea.Msg{second, first} {
		_, cmd := m.Update(msg)
		deliverThread(m, cmd)
	}
	m = s.workspace(t)
	threadKeys(m, tea.KeyF3)
	if got := m.top().form.values["harness"]; got != "claude" {
		t.Errorf("last harness = %q", got)
	}
	threadPick(t, m, "harness", "codex")
	f := m.top().form
	if f.values["permission_mode"] != "ask" || f.values["model"] != "early" {
		t.Fatal(f.values)
	}
}

func TestTUIChangeModelChecksEffortBeforeUnload(t *testing.T) {
	s := newThreadFixture(t)
	m := s.workspace(t)
	m.form("thread update", map[string]string{"id": "abc", "run_id": "run", "session_id": "sess", "harness": "codex", "cwd": "/old", "model": "small", "effort": "high"})
	p := m.top()
	threadPick(t, m, "model", "low-only")
	m.submit(p)
	threadKeys(m, tea.KeyDown, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "supported effort") {
		t.Fatal(m.View().Content)
	}
}

func TestTUIClearEffortFromPicker(t *testing.T) {
	s := newThreadFixture(t)
	m := s.workspace(t)
	m.form("thread update", map[string]string{"id": "abc", "harness": "codex", "cwd": "/old", "model": "low-only", "effort": "high"})
	threadPick(t, m, "effort", "Native default")
	if m.top().form.values["effort"] != "" {
		t.Fatal("did not clear effort")
	}
}

func TestTUIRejectsAnUnroutableExplicitModel(t *testing.T) {
	check := threadCheck{requiredModel: true, query: threadQuery{model: "unknown/free"}}
	if field, problem := check.problem(""); field != "model" || problem == "" {
		t.Fatal("model selection was still unverified")
	}
}
