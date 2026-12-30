package transport

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Settings serializes configuration changes across all listeners of one instance.
type Settings struct {
	Runtime     *core.Runtime
	mu          sync.Mutex
	Config      config.Config
	Args        []string
	Identity    api.Identity
	Log         *logkit.Log
	Telemetry   *telemetry.Pipeline
	SystemLevel *slog.LevelVar
	incoming    attempts
	Restart     chan struct{}
	Next        config.Config
	restarting  bool
}

type settingsResult struct {
	api.Identity
	Path     string            `json:"path"`
	Revision string            `json:"revision"`
	File     map[string]string `json:"file"`
	Running  map[string]string `json:"running"`
	Next     map[string]string `json:"next"`
}
type settingsTarget struct {
	Instance string `json:"instance"`
	Revision string `json:"revision"`
}
type configureParams struct {
	Instance string            `json:"instance"`
	Revision string            `json:"revision"`
	Changes  map[string]string `json:"changes"`
}
type logEntry struct {
	Time        string `json:"time"`
	Level       string `json:"level"`
	Component   string `json:"component"`
	Message     string `json:"message"`
	RequestID   string `json:"request_id,omitempty"`
	OperationID int64  `json:"operation_id,omitempty"`
}

func (s *Settings) authorize(ctx context.Context) error {
	c, _ := ctx.Value(credentialsKey{}).(credentials)
	if s == nil || c.id == "" || c.verify == nil || !c.verify(false) || !slices.Contains(strings.Split(os.Getenv("TARIBOY_SETTINGS_OPERATORS"), ","), c.id) {
		return &rpckit.Error{Code: -32003, Message: "Daemon settings require host permission (TARIBOY_SETTINGS_OPERATORS)."}
	}
	return nil
}

func (s *Settings) register(reg *rpckit.Registry) error {
	return errors.Join(
		api.RegisterOperator(reg, "daemon.module-settings", nil, s.moduleSettings),
		api.RegisterOperator(reg, "daemon.configure-module", nil, s.configureModule),
		api.RegisterOperator(reg, "daemon.settings", nil, func(ctx context.Context, _ struct{}) (settingsResult, error) {
			return s.control(ctx, "read", settingsTarget{}, nil)
		}),
		api.RegisterOperator(reg, "daemon.configure", nil, func(ctx context.Context, p configureParams) (settingsResult, error) {
			return s.control(ctx, "save", settingsTarget{p.Instance, p.Revision}, p.Changes)
		}),
		api.RegisterOperator(reg, "daemon.reload", nil, func(ctx context.Context, p settingsTarget) (settingsResult, error) {
			return s.control(ctx, "reload", p, nil)
		}),
		api.RegisterOperator(reg, "daemon.restart", nil, func(ctx context.Context, p settingsTarget) (bool, error) {
			_, err := s.control(ctx, "restart", p, nil)
			return err == nil, err
		}),
		api.RegisterOperator(reg, "daemon.logs", nil, s.logs))
}

func (s *Settings) control(ctx context.Context, action string, target settingsTarget, changes map[string]string) (settingsResult, error) {
	var empty settingsResult
	if err := s.authorize(ctx); err != nil {
		return empty, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorize(ctx); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	doc, err := config.ReadSettings(s.Config.File)
	if err != nil {
		return empty, &rpckit.Error{Code: -32000, Message: "Cannot read settings. Check the configuration file on the host."}
	}
	conflict := &rpckit.Error{Code: -32001, Message: "The daemon or file changed. Refresh settings before trying again."}
	if s.restarting || action != "read" && (target.Instance != s.Identity.Instance || target.Revision != doc.Revision) {
		return empty, conflict
	}
	if action == "save" {
		if len(changes) == 0 {
			return empty, &rpckit.Error{Code: -32602, Message: "No settings supplied"}
		}
		if _, err := doc.Update(s.Args, changes); err != nil {
			if errors.Is(err, config.ErrConflict) {
				return empty, conflict
			}
			return empty, &rpckit.Error{Code: -32000, Message: "Cannot save settings. Check the values, access mode and file permissions."}
		}
		doc, err = config.ReadSettings(s.Config.File)
		if err != nil {
			return empty, conflict
		}
	}
	next, err := doc.Resolve(s.Args)
	if err != nil {
		return empty, &rpckit.Error{Code: -32000, Message: "Check the configuration on the host before applying settings."}
	}
	switch action {
	case "reload":
		level, _ := config.LogLevel(next.Logging.Level)
		if s.SystemLevel != nil {
			s.SystemLevel.Set(level)
		} else {
			s.Log.SetLevel(level)
		}
		s.Config.Logging.Level = next.Logging.Level
	case "restart":
		session, _ := ctx.Value(sessionKey{}).(*session)
		if session == nil || rpckit.PeerFromContext(ctx) != nil {
			return empty, &rpckit.Error{Code: -32601, Message: "Restart requires HTTP."}
		}
		if err := preflight(next); err != nil {
			return empty, &rpckit.Error{Code: -32000, Message: "Restart blocked. Check the installation, helpers and access settings on the host."}
		}
		s.restarting = true
		s.Next = next
		// The HTTP handler cancels the session after writing the acknowledgment.
		context.AfterFunc(session.ctx, func() { close(s.Restart) })
		return empty, nil
	}
	return settingsResult{s.Identity, doc.Path, doc.Revision, doc.Fields, s.Config.Values(), next.Values()}, nil
}

func preflight(c config.Config) error {
	if _, err := config.Helper(c.ShimBin, "tariboy-shim"); err != nil {
		return err
	}
	if _, err := config.Helper(c.MailBin, "tariboy-mail"); err != nil {
		return err
	}
	if c.Mode == "secure" {
		if _, err := os.Stat(c.BaseDir + "/auth/auth.db"); err != nil {
			return err
		}
	} else if c.TokenFile != "" {
		if _, err := config.ReadToken(c.TokenFile); err != nil {
			return err
		}
	}
	if _, err := c.TelemetryOptions(); err != nil {
		return err
	}
	return c.CheckProxy()
}

func (s *Settings) logs(ctx context.Context, _ struct{}) ([]logEntry, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var rows []logEntry
	s.mu.Lock()
	path := s.Config.Log()
	s.mu.Unlock()
	err := logkit.Read(ctx, path, logkit.Filter{Level: slog.LevelDebug, Tail: 64}, func(r logkit.Record) error {
		rows = append(rows, logEntry{r.Time.Format(time.RFC3339), strings.ToLower(r.Level.String()), r.Component, r.Message, r.RequestID, r.OperationID})
		return nil
	})
	if err != nil {
		return nil, &rpckit.Error{Code: -32000, Message: "Could not read the daemon log."}
	}
	return rows, nil
}
