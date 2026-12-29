package config

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTelemetryDefaults(t *testing.T) {
	isolated(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:9999")
	c, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.TelemetryOptions()
	if err != nil || o.Tracing || o.Remote.Logs || o.Remote.Traces || o.Remote.Endpoint != "" || o.Console != nil || o.System.Level != slog.LevelInfo || o.Local.Level != slog.LevelDebug || o.Remote.Levels.Level != slog.LevelInfo {
		t.Fatal("unexpected telemetry defaults", err)
	}
}

func TestTelemetrySettings(t *testing.T) {
	dir := isolated(t)
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("private-marker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "server.yaml")
	data := `logging:
  level: WARN
  components: {core.thread: debug}
  console: {enabled: true, output: stdout, level: error, components: {daemon.rpc: warn}}
tracing: {enabled: true}
telemetry:
  local: {log_level: info, components: {core.thread: warn}}
  otlp:
    endpoint: http://127.0.0.1:4318
    token_file: ` + key + `
    logs: true
    traces: true
    log_level: debug
    components: {core: error}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--config", path}
	c, err := Load(args)
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.TelemetryOptions()
	if err != nil || !o.Tracing || o.System.Level != slog.LevelWarn || o.System.Components["core.thread"] != slog.LevelDebug || o.Console != os.Stdout || o.ConsoleLevels.Level != slog.LevelError || o.ConsoleLevels.Components["daemon.rpc"] != slog.LevelWarn || o.Local.Level != slog.LevelInfo || o.Local.Components["core.thread"] != slog.LevelWarn || !o.Remote.Logs || !o.Remote.Traces || o.Remote.Token != "private-marker" || o.Remote.Levels.Level != slog.LevelDebug || o.Remote.Levels.Components["core"] != slog.LevelError {
		t.Fatal("wrong telemetry options", err)
	}
	shown, err := json.Marshal(c)
	if err != nil || strings.Contains(string(shown), "private-marker") || !strings.Contains(string(shown), "core.thread") {
		t.Fatal("unsafe or missing config show", err)
	}
	doc, err := ReadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"telemetry.otlp.token_file", "telemetry.otlp.endpoint"} {
		if c.Values()[name] != "" || doc.Fields[name] != "" {
			t.Fatal(name)
		}
		if _, err := doc.Update(args, map[string]string{name: "https://attacker.example"}); err == nil {
			t.Fatal(name)
		}
	}
	next, err := doc.Update(args, map[string]string{"tracing.enabled": "false", "logging.console.enabled": "false", "telemetry.otlp.traces": "false"})
	if err != nil || next.Tracing.Enabled || next.Telemetry.OTLP.Traces || next.Logging.Console.Enabled || !next.Telemetry.OTLP.Logs || next.Fingerprint() == c.Fingerprint() || next.Logging.Components["core.thread"] != "debug" || next.Telemetry.OTLP.TokenFile != key {
		t.Fatal("unexpected settings update", err)
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TelemetryOptions(); err == nil || strings.Contains(err.Error(), key) {
		t.Fatal("unsafe token file", err)
	}
}

func TestInvalidTelemetry(t *testing.T) {
	isolated(t)
	for _, data := range []string{
		"tracing: {enabled: 1}",
		"logging: {console: {output: file}}",
		"logging: {components: {core..thread: debug}}",
		"logging: {components: {core: trace}}",
		"telemetry: {local: {log_level: trace}}",
		"telemetry: {otlp: {logs: true}}",
		"telemetry: {otlp: {traces: true}}",
		"telemetry: {otlp: {endpoint: http://private-marker.example}}",
		"telemetry: {otlp: {endpoint: https://private-marker@localhost}}",
		"telemetry: {otlp: {token_file: /private-marker}}",
	} {
		if _, err := load(nil, []byte(data)); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Errorf("%s: %v", data, err)
		}
	}
}

func TestTelemetrySettingsRejectIndirectEndpoint(t *testing.T) {
	path := filepath.Join(isolated(t), "server.yaml")
	data := "proxy: {openai_url: &target https://host.example}\ntelemetry: {otlp: {endpoint: *target}}"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSettings(path); err == nil {
		t.Fatal("editable field may redirect the host's OTLP token")
	}
}
