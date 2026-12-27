package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditSettings(t *testing.T) {
	dir := t.TempDir()
	isolated(t)
	t.Setenv("TARIBOY_BASE_DIR", dir)
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_ACCESS_MODE", "")
	args := []string{"--listen=", "--thread-idle-timeout=3m"}
	c, err := Load(args)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.File, []byte("# retained\nthread_idle_timeout: 7m\nproxy:\n  transcript_bodies: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := ReadSettings(c.File)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Fields["thread_idle_timeout"] != "7m0s" {
		t.Fatal(doc.Fields)
	}
	for _, bad := range []map[string]string{{"proxy.enabled": "false"}, {"logging.level": "secret"}, {"context": "x"}, {"mail.retry_delay": "bad"}, {"proxy.agent_budget": "1\nmode: secure"}, {"logging": "x"}, {"runtime_dir": "relative"}} {
		if _, err := doc.Update(args, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	next, err := doc.Update(args, map[string]string{"logging.level": "debug", "proxy.agent_budget": "3.5", "mail.retry_delay": "2s", "proxy.input_per_million": "0"})
	if err != nil || next.Logging.Level != "debug" || next.Proxy.AgentBudget != 3.5 || !next.Proxy.ExplicitRates || next.Proxy.TranscriptBodies || next.ThreadIdleTimeout.String() != "3m0s" {
		t.Fatal(next, err)
	}
	if _, err := doc.Update(args, map[string]string{"logging.level": "error"}); err == nil {
		t.Fatal("stale revision accepted")
	}
	data, _ := os.ReadFile(c.File)
	if !strings.Contains(string(data), "# retained") || !strings.Contains(string(data), "7m") {
		t.Fatal(string(data))
	}
	doc, err = ReadSettings(c.File)
	if err != nil {
		t.Fatal(err)
	}
	next, err = doc.Update(args, map[string]string{"proxy.input_per_million": ""})
	if err != nil || next.Proxy.ExplicitRates {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "other")
	if err := os.Symlink(c.File, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSettings(link); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestCreatePrivateSettings(t *testing.T) {
	home := isolated(t)
	t.Setenv("TARIBOY_BASE_DIR", home)
	d, err := ReadSettings(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.Update(nil, map[string]string{"proxy.transcript_bodies": "false", "mail.batch_size": "2", "operations.retention.logs_days": "12", "logging.rotation.max_files": "7"})
	if err != nil || c.Mail.BatchSize != 2 || c.Logging.Rotation.MaxFiles != 7 || c.Operations.Retention.LogsDays != 12 || c.Proxy.TranscriptBodies || c.Proxy.ExplicitRates {
		t.Fatal(err, c)
	}
	st, err := os.Stat(d.Path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if len(c.Values()) != 44 {
		t.Fatalf("check editable fields against the UI catalog: %v", c.Values())
	}
}

func TestSettingsShowTypedFileValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := "proxy:\n  transcript_bodies: yes\nlogging:\n  level: WARN\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := ReadSettings(path)
	if err != nil || len(d.Fields) != 2 || d.Fields["proxy.transcript_bodies"] != "true" || d.Fields["logging.level"] != "warn" {
		t.Fatal(d.Fields, err)
	}
}
