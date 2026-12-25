package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolated(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, pair := range os.Environ() {
		k, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(k, "TARIBOY_") {
			t.Setenv(k, "")
		}
	}
	t.Setenv("HOME", root)
	return root
}

func TestPrecedence(t *testing.T) {
	home := isolated(t)
	file := filepath.Join(home, "external.yaml")
	data := "base_dir: " + home + "/custom\nshim_bin: from-file\nmail_bin: configured\nproxy:\n  enabled: true\n  input_per_million: 5\n"
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_CONFIG", file)
	t.Setenv("TARIBOY_SHIM_BIN", "from-env")
	t.Setenv("TARIBOY_PROXY_INPUT_PER_MILLION", "3.5")
	c, err := Load([]string{"--mail-bin", "from-cli", "--proxy=false"})
	if err != nil || c.BaseDir != home+"/custom" || c.ShimBin != "from-env" || c.MailBin != "from-cli" || c.Proxy.Enabled || c.Proxy.InputPerMillion != 3.5 {
		t.Fatal(c, err)
	}
	if _, err := os.Stat(c.BaseDir); !os.IsNotExist(err) {
		t.Fatal("created data before preflight")
	}
	t.Setenv("TARIBOY_BASE_DIR", home+"/other")
	other, err := Load(nil)
	if err != nil || other.RuntimeDir == c.RuntimeDir || !other.Proxy.Enabled {
		t.Fatal(other, err)
	}
}

func TestDefaultFileReadOnce(t *testing.T) {
	home := isolated(t)
	base := filepath.Join(home, ".tariboy-next")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "config.yaml"), []byte("base_dir: "+home+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("unexpected: true"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(nil)
	if err != nil || c.BaseDir != home || c.Listen != "" || !c.Proxy.Enabled || !c.Proxy.TranscriptBodies {
		t.Fatal(c, err)
	}
}

func TestRejectInvalid(t *testing.T) {
	home := isolated(t)
	file := filepath.Join(home, "config.yaml")
	for _, data := range []string{"unknown: secret", "listen: 0.0.0.0:8000\ntoken_file: /token", "listen: 127.0.0.1:8080", "proxy:\n  agent_budget: -1", "---\n{}\n---\n{}", "base_dir: relative"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load([]string{"--config", file}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: %v", data, err)
		}
	}
}

func TestFlagOverridesBadEnvironment(t *testing.T) {
	isolated(t)
	t.Setenv("TARIBOY_PROXY", "bad")
	if c, err := Load([]string{"--proxy=false"}); err != nil || c.Proxy.Enabled {
		t.Fatal(c, err)
	}
}

func TestExplicitBaseWithoutHome(t *testing.T) {
	base := isolated(t)
	t.Setenv("HOME", "")
	file := filepath.Join(base, "config.yaml")
	if err := os.WriteFile(file, []byte("base_dir: "+base), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--base-dir", base}, {"--config", file}} {
		if c, err := Load(args); err != nil || c.BaseDir != base {
			t.Fatal(c, err)
		}
	}
}
func TestHelper(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := filepath.Base(exe)
	fallback := filepath.Join(dir, name)
	if err := os.WriteFile(fallback, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got, err := Helper("", name); err != nil || got != exe {
		t.Fatal(got, err)
	}
	if got, err := Helper(name, name); err != nil || got != fallback {
		t.Fatal(got, err)
	}
}

func TestInvalidHelper(t *testing.T) {
	isolated(t)
	for _, key := range []string{"--shim-bin", "--mail-bin"} {
		if _, err := Load([]string{key, "./helper"}); err == nil {
			t.Errorf("%s: relative path accepted", key)
		}
	}
}

func TestParallelDefaults(t *testing.T) {
	home := isolated(t)
	c, err := Load(nil)
	if err != nil || c.BaseDir != filepath.Join(home, ".tariboy-next") || !strings.HasPrefix(filepath.Base(c.RuntimeDir), "tbn-") {
		t.Fatal(c, err)
	}
}

func TestFingerprintRelativeCredentials(t *testing.T) {
	home := isolated(t)
	for _, flag := range []string{"--token-file", "--proxy-openai-key-file", "--proxy-anthropic-key-file"} {
		t.Chdir(home)
		c, err := Load([]string{flag, "secret"})
		if err != nil {
			t.Fatal(err)
		}
		t.Chdir(t.TempDir())
		other, err := Load([]string{flag, "secret"})
		if err != nil {
			t.Fatal(err)
		}
		if c.Fingerprint() == other.Fingerprint() {
			t.Errorf("%s matched from different directories", flag)
		}
	}
}

func TestMissingHelperAllowsOfflineConfig(t *testing.T) {
	isolated(t)
	t.Setenv("PATH", t.TempDir())
	c, err := Load([]string{"--shim-bin", "missing"})
	if err != nil || c.ShimBin != "missing" || c.Fingerprint() != "" {
		t.Fatal(c, err)
	}
}

func TestLegacyFingerprint(t *testing.T) {
	c := Config{BaseDir: "/base", RuntimeDir: "/run", Proxy: Proxy{Enabled: true}}
	if got := c.Fingerprint(); got != "16cd04b118098b7f27bb39c80ac5072c6f3cf39847c39badae24fa04f4453ce2" {
		t.Fatal(got)
	}
}

func TestLogSettings(t *testing.T) {
	file := filepath.Join(isolated(t), "config.yaml")
	for _, tc := range []struct {
		settings string
		valid    bool
	}{
		{"level: debug, rotation: {max_size: 1KB, max_files: 3, max_age_days: 1}", true},
		{"level: trace", false}, {"rotation: {max_size: 999999999999999GB}", false},
		{"rotation: {max_files: 1001}", false}, {"rotation: {max_age_days: -1}", false},
	} {
		if err := os.WriteFile(file, []byte("logging: {"+tc.settings+"}"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load([]string{"--config", file}); (err == nil) != tc.valid {
			t.Error(tc.settings, err)
		}
	}
}

func TestOperationRetention(t *testing.T) {
	file := filepath.Join(isolated(t), "config.yaml")
	load := func(settings string) (Config, error) {
		if err := os.WriteFile(file, []byte("operations: {retention: {"+settings+"}}"), 0600); err != nil {
			t.Fatal(err)
		}
		return Load([]string{"--config", file})
	}
	c, err := load("history_days: 2, logs_days: 1, logs_max_size: 1GB, operation_max_log_size: 5KB")
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Operations.Policy()
	if err != nil || p.HistoryAge != 48*time.Hour || p.LogsAge != 24*time.Hour || p.MaxBytes != 1e9 || p.OperationBytes != 5000 {
		t.Fatal(p, err)
	}
	for _, s := range []string{"history_days: -1", "logs_days: 1000000", "logs_max_size: 0", "operation_max_log_size: 3GBB"} {
		if _, err := load(s); err == nil {
			t.Error(s)
		}
	}
}

func TestThreadIdleTimeout(t *testing.T) {
	home := isolated(t)
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte("thread_idle_timeout: 5m\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load([]string{"--config", path})
	if err != nil || c.ThreadIdleTimeout != 5*time.Minute {
		t.Fatal(c, err)
	}
	if _, err := Load([]string{"--thread-idle-timeout=-1m"}); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestMailPolicy(t *testing.T) {
	file := filepath.Join(isolated(t), "config.yaml")
	load := func(settings string) (Config, error) {
		if err := os.WriteFile(file, []byte("mail: {"+settings+"}"), 0600); err != nil {
			t.Fatal(err)
		}
		return Load([]string{"--config", file})
	}
	c, err := load("max_queue_size: 4, max_message_size: 8KiB, batch_size: 2, max_batch_size: 16KiB, max_result_size: 900KiB, retry_delay: 2m, error_max_attempts: 9")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Mail.Policy
	if p.MaxQueueSize != 4 || p.MaxMessageSize != 8192 || p.MaxBatchSize != 16384 || p.BatchSize != 2 || p.MaxResultSize != 900<<10 || p.RetryDelay != 2*time.Minute || p.MaxAttempts != 5 || p.ErrorMaxAttempts != 9 {
		t.Fatal(p)
	}
	for _, s := range []string{"max_queue_size: 0", "max_message_size: 80KiB", "max_result_size: 1MiB", "retry_delay: -1s", "error_retry_delay: 31m", "page_size: 0", "error_max_attempts: 0"} {
		if _, err := load(s); err == nil {
			t.Error(s)
		}
	}
}

func TestOpenLogRejectsUnsafeTargets(t *testing.T) {
	c := Config{BaseDir: t.TempDir()}
	f, err := OpenLog(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(c.Log(), 0644); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if f, err := OpenLog(c); err == nil {
			f.Close()
			t.Fatal("accepted unsafe log target")
		}
	}
	reject()
	if err := os.Chmod(c.Log(), 0600); err != nil {
		t.Fatal(err)
	}
	other := c.BaseDir + "/other"
	if err := os.Link(c.Log(), other); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(c.Log()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, c.Log()); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(c.Log()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(c.Log()), 0755); err != nil {
		t.Fatal(err)
	}
	reject()
	if _, err := os.Lstat(c.Log()); !os.IsNotExist(err) {
		t.Fatal("created log in public directory", err)
	}
}

func TestSplitDaemonFlags(t *testing.T) {
	args := []string{"--base-dir", "/tmp/private", "--proxy=false", "agent", "list", "--json"}
	flags, command, err := Split(args)
	if err != nil || strings.Join(flags, " ") != "--base-dir /tmp/private --proxy=false" || strings.Join(command, " ") != "agent list --json" {
		t.Fatal(flags, command, err)
	}
	if _, _, err := Split([]string{"--runtime-dir"}); err == nil {
		t.Fatal("accepted missing flag value")
	}
}

func TestAutomaticProxy(t *testing.T) {
	isolated(t)
	c, err := Load(nil)
	if err != nil || !c.Proxy.Enabled || !c.Proxy.TranscriptBodies {
		t.Fatal(c.Proxy, err)
	}
	c, err = Load([]string{"--proxy-transcript-bodies=false"})
	if err != nil || c.Proxy.TranscriptBodies {
		t.Fatal(c.Proxy, err)
	}
	var out strings.Builder
	Help(&out)
	if strings.Contains(out.String(), "key-file") || strings.Contains(out.String(), "enable AI proxy") {
		t.Fatal(out.String())
	}
}

func TestProxyExplicitZeroRates(t *testing.T) {
	file := filepath.Join(isolated(t), "config.yaml")
	if err := os.WriteFile(file, []byte("proxy:\n  input_per_million: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--config", file}, {"--proxy-output-per-million=0"}} {
		c, err := Load(args)
		if err != nil || !c.Proxy.ExplicitRates {
			t.Fatal(c.Proxy, err)
		}
	}
}
