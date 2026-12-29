package daemon

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Keep the export catalog closed even when a caller supplies a dynamic message.
func diagnosticName(s string) bool {
	switch s {
	case "proxy", "proxy.request", "proxy.first_byte", "system", "daemon", "rpc", "operation", "operations", "core",
		"listening", "stopping", "Operation cleanup incomplete", "authentication", "RPC request",
		"operation.canceled", "Operation canceled", "operation.result_too_large", "operation.interrupted", "operation.storage_error",
		"module.invalid_result", "request_failed", "harness.permission_mode", "image.not_found", "image.registry_failed",
		"iteration.busy", "iteration.detached", "iteration.dimensions", "iteration.invalid_keys", "iteration.no_steering",
		"iteration.no_terminal", "iteration.terminal_unavailable", "iteration.unavailable", "iteration.uncertain",
		"library.rejected", "thread.busy", "thread.idle", "thread.lost", "thread.uncertain",
		"operation.started", "operation.finished", "delivery.accepted", "delivery.steer", "delivery.send",
		"thread changed", "thread observation failed", "thread poll failed", "mail expiration", "iteration loop",
		"iteration", "iteration ended", "iteration log unavailable", "agent API", "remove iteration programs",
		"module assets unavailable", "module program conflicts with PATH, use ttool instead",
		"core.module", "core.module.invoke", "core.module.event", "core.module.operation", "core.module.callback", "core.module.start", "core.module.stop", "core.module.launch", "core.module.stream",
		"core.mail", "core.mail.current", "core.mail.ack", "core.mail.send", "core.mail.reply", "core.mail.read", "core.mail.list",
		"core.tool", "core.tool.call", "core.tool.list",
		"core.runtime", "core.runtime.start", "core.runtime.recover",
		"core.thread", "core.thread.create", "core.thread.send", "core.thread.history_wait", "core.thread.refresh_wait",
		"core.thread.read", "core.thread.ensure", "core.thread.launch", "core.thread.ready", "core.thread.delivery",
		"core.thread.history", "core.thread.agent", "core.thread.process", "core.thread.start", "core.thread.cancel",
		"core.thread.unload", "core.thread.remove", "core.thread.respond", "core.thread.finish", "core.thread.fork",
		"core.thread.update", "core.thread.archive", "core.thread.restore",
		"core.agent", "core.agent.create", "core.agent.update", "core.agent.patch", "core.agent.assign", "core.agent.start",
		"core.agent.stop", "core.agent.reset", "core.agent.remove",
		"core.iteration", "core.iteration.start", "core.iteration.schedule", "core.iteration.reserve", "core.iteration.prepare",
		"core.iteration.launch", "core.iteration.recover", "core.iteration.finish", "core.iteration.send", "core.iteration.send_keys",
		"core.iteration.wait", "core.iteration.steer", "core.iteration.cancel", "core.iteration.history", "core.iteration.respond":
		return true
	}
	if method, ok := strings.CutPrefix(s, "Starting "); ok {
		return transport.RPCName("rpc." + method)
	}
	return transport.RPCName(s)
}

// Bind the provider only after Core has acquired the base and before Start.
type deferredProvider struct{ trace.TracerProvider }

func prepareTelemetry(opts *core.Options, signals telemetry.Options, control *transport.Settings) *deferredProvider {
	provider := &deferredProvider{noop.NewTracerProvider()}
	if signals.Tracing {
		opts.TracerProvider = provider
	}
	opts.ProcessPolicy = observe.Policy(signals.Policy())
	if opts.ProcessPolicy.Logs {
		opts.Collect = func(data []byte, channel string) error {
			return control.Telemetry.Ingest(data, channel)
		}
	}
	return provider
}

func openTelemetry(control *transport.Settings, base *logkit.Log, opts telemetry.Options, provider *deferredProvider) (*slog.Logger, error) {
	c := control.Config
	if !c.Tracing.Enabled && !c.Telemetry.OTLP.Logs && !c.Logging.Console.Enabled && len(c.Logging.Components) == 0 {
		return base.Logger, nil
	}
	level := new(slog.LevelVar)
	level.Set(opts.System.Level)
	opts.System.Base = level
	opts.Allow = diagnosticName
	opts.Warn = func(n uint64) {
		base.Logger.Warn(fmt.Sprintf("Telemetry delivery failed for %d records", n), "code", "telemetry.dropped")
	}
	p, err := telemetry.Open(filepath.Join(filepath.Dir(c.Log()), "telemetry"), opts)
	if err != nil {
		return nil, err
	}
	provider.TracerProvider = p.Provider
	base.SetLevel(slog.LevelDebug)
	control.Telemetry, control.SystemLevel = p, level
	handler := base.Logger.Handler()
	// Admin requests and loss reports only belong in the system log.
	base.Logger = slog.New(p.SystemHandler(handler))
	return slog.New(p.Handler(handler)), nil
}
