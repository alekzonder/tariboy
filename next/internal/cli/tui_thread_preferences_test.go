package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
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
	var reg rpckit.Registry
	reg.SetFallback(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if method != "daemon.identity" || string(params) != "{}" {
			t.Errorf("unexpected RPC %s %s", method, params)
		}
		return identity()
	})
	proof, err := config.NewProof(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := http.NewServeMux()
	h.Handle("/proof", config.AdminProof(proof))
	h.Handle("/rpc", &reg)
	srv := httptest.NewServer(h)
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
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reg.ServeHTTP(w, r.WithContext(api.WithIdentity(r.Context(), "one", "alice")))
	})}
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
