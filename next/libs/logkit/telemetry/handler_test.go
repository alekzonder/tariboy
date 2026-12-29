package telemetry

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/logkit"
	"go.opentelemetry.io/otel/trace"
)

func TestLevels(t *testing.T) {
	path := t.TempDir() + "/daemon.log"
	base, err := logkit.Open(path, logkit.Options{Level: slog.LevelDebug})
	if err != nil {
		t.Fatal(err)
	}
	var console, bridge bytes.Buffer
	p := Pipeline{
		opts: Options{
			System: Levels{Level: slog.LevelInfo, Components: map[string]slog.Level{
				"core.thread": slog.LevelDebug, "core.thread.session": slog.LevelError,
			}},
			Console:       &console,
			ConsoleLevels: Levels{Level: slog.LevelWarn, Components: map[string]slog.Level{"rpc": slog.LevelDebug}},
		},
		bridge: slog.NewJSONHandler(&bridge, &slog.HandlerOptions{Level: slog.LevelDebug}),
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})
	ctx := trace.ContextWithSpanContext(logkit.WithIDs(t.Context(), "req_123", 314159265358), sc)
	logger := slog.New(p.Handler(base.Logger.Handler())).With("component", "core", "prompt", "private")
	logger.DebugContext(ctx, "nested", "component", "core.thread.send")
	logger.DebugContext(ctx, "sibling", "component", "core.threads")
	logger.WarnContext(ctx, "longest", "component", "core.thread.session")
	logger.With("component", "rpc").WithGroup("meta").With("component", "core.thread").DebugContext(ctx, "console", "code", "private")
	logger.ErrorContext(ctx, "Bearer private", "code", "https://private", "thread_id", "private", "error", "private")
	if err := base.Close(); err != nil {
		t.Fatal(err)
	}
	system, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sink    string
		records string
		want    []string
		count   int
	}{
		{"system", string(system), []string{"nested", sc.TraceID().String(), sc.SpanID().String()}, 2},
		{"console", console.String(), []string{"longest", "console"}, 3},
		{"bridge", bridge.String(), []string{"nested", "sibling", "longest", "console"}, 5},
	} {
		if strings.Count(tc.records, "\n") != tc.count || strings.Contains(tc.records, "private") {
			t.Fatalf("%s: %s", tc.sink, tc.records)
		}
		for _, want := range append(tc.want, "[redacted]", "req_123", "314159265358") {
			if !strings.Contains(tc.records, want) {
				t.Fatalf("%s missing %s: %s", tc.sink, want, tc.records)
			}
		}
	}
}

func TestBaseLevelChanges(t *testing.T) {
	l, err := logkit.Open(t.TempDir()+"/log", logkit.Options{Level: slog.LevelWarn})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	logger := slog.New((&Pipeline{}).Handler(l.Logger.Handler()))
	if logger.Enabled(t.Context(), slog.LevelInfo) {
		t.Fatal("ignored base level")
	}
	l.SetLevel(slog.LevelDebug)
	if !logger.Enabled(t.Context(), slog.LevelDebug) {
		t.Fatal("ignored updated base level")
	}
}

func TestBaseAloneIsSanitized(t *testing.T) {
	var b bytes.Buffer
	base := slog.NewJSONHandler(&b, nil)
	logger := slog.New((&Pipeline{}).Handler(base))
	logger.Info("Ready", "secret", "private")
	if !strings.Contains(b.String(), "Ready") || strings.Contains(b.String(), "private") {
		t.Fatalf("unfiltered base: %s", b.String())
	}
}

func TestLiveBaseWithOverrides(t *testing.T) {
	var b bytes.Buffer
	var level slog.LevelVar
	p := Pipeline{opts: Options{System: Levels{Base: &level, Components: map[string]slog.Level{"core": slog.LevelDebug}}}}
	logger := slog.New(p.Handler(slog.NewJSONHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger.Info("first")
	level.Set(slog.LevelError)
	logger.Info("second")
	logger.Debug("third", "component", "core.thread")
	if !strings.Contains(b.String(), "first") || strings.Contains(b.String(), "second") || !strings.Contains(b.String(), "third") {
		t.Fatal(b.String())
	}
}
