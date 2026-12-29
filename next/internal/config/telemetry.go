package config

import (
	"errors"
	"log/slog"
	"os"
	"regexp"

	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
)

type Tracing struct {
	Enabled bool `yaml:"enabled" json:"enabled"`
}

type Telemetry struct {
	Local struct {
		LogLevel   string            `yaml:"log_level" json:"log_level"`
		Components map[string]string `yaml:"components" json:"components,omitempty"`
	} `yaml:"local" json:"local"`
	OTLP struct {
		Endpoint   string            `yaml:"endpoint" json:"endpoint"`
		TokenFile  string            `yaml:"token_file" json:"token_file"`
		Traces     bool              `yaml:"traces" json:"traces"`
		Logs       bool              `yaml:"logs" json:"logs"`
		LogLevel   string            `yaml:"log_level" json:"log_level"`
		Components map[string]string `yaml:"components" json:"components,omitempty"`
	} `yaml:"otlp" json:"otlp"`
}

var componentName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*(\.[a-zA-Z][a-zA-Z0-9_-]*)*$`)

func logLevels(base string, overrides map[string]string) (telemetry.Levels, error) {
	level, err := LogLevel(base)
	if err != nil {
		return telemetry.Levels{}, err
	}
	out := telemetry.Levels{Level: level, Components: make(map[string]slog.Level, len(overrides))}
	for name, value := range overrides {
		if len(name) > 128 || !componentName.MatchString(name) || value == "" {
			return telemetry.Levels{}, errors.New("invalid logging component or empty level")
		}
		level, err := LogLevel(value)
		if err != nil {
			return telemetry.Levels{}, err
		}
		out.Components[name] = level
	}
	return out, nil
}

func (c Config) telemetryOptions() (telemetry.Options, error) {
	rotation, err := c.Logging.Options()
	if err != nil {
		return telemetry.Options{}, err
	}
	opts := telemetry.Options{Service: "tariboyd", Tracing: c.Tracing.Enabled, Rotation: rotation}
	console, local, remote := c.Logging.Console, c.Telemetry.Local, c.Telemetry.OTLP
	if local.LogLevel == "" {
		local.LogLevel = "debug"
	}
	if console.Level == "" {
		console.Level = "warn"
	}
	if console.Output != "" && console.Output != "stderr" && console.Output != "stdout" {
		return telemetry.Options{}, errors.New("logging.console.output must be stderr or stdout")
	}
	if console.Enabled {
		opts.Console = os.Stderr
		if console.Output == "stdout" {
			opts.Console = os.Stdout
		}
	}
	if opts.System, err = logLevels(c.Logging.Level, c.Logging.Components); err != nil {
		return telemetry.Options{}, err
	}
	if opts.ConsoleLevels, err = logLevels(console.Level, console.Components); err != nil {
		return telemetry.Options{}, err
	}
	if opts.Local, err = logLevels(local.LogLevel, local.Components); err != nil {
		return telemetry.Options{}, err
	}
	opts.Remote = telemetry.Remote{Endpoint: remote.Endpoint, Logs: remote.Logs, Traces: remote.Traces}
	if opts.Remote.Levels, err = logLevels(remote.LogLevel, remote.Components); err != nil {
		return telemetry.Options{}, err
	}
	if remote.TokenFile != "" && remote.Endpoint == "" {
		return telemetry.Options{}, errors.New("telemetry.otlp.token_file requires an endpoint")
	}
	return opts, opts.Remote.Validate()
}

// TelemetryOptions reads credentials only for host preflight and startup.
func (c Config) TelemetryOptions() (telemetry.Options, error) {
	opts, err := c.telemetryOptions()
	if err != nil {
		return telemetry.Options{}, err
	}
	if key := c.Telemetry.OTLP.TokenFile; key != "" {
		opts.Remote.Token, err = readToken(key, true)
		if err != nil {
			return telemetry.Options{}, errors.New("telemetry.otlp.token_file requires a private 0600 bearer token file")
		}
	}
	return opts, nil
}
