package config

import (
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/logkit"
)

type Logging struct {
	Level      string            `yaml:"level" json:"level"`
	Components map[string]string `yaml:"components" json:"components,omitempty"`
	Console    struct {
		Enabled    bool              `yaml:"enabled" json:"enabled"`
		Output     string            `yaml:"output" json:"output"`
		Level      string            `yaml:"level" json:"level"`
		Components map[string]string `yaml:"components" json:"components,omitempty"`
	} `yaml:"console" json:"console,omitzero"`
	Rotation struct {
		MaxSize    string `yaml:"max_size" json:"max_size"`
		MaxFiles   int    `yaml:"max_files" json:"max_files"`
		MaxAgeDays int    `yaml:"max_age_days" json:"max_age_days"`
	} `yaml:"rotation" json:"rotation"`
}

func LogLevel(level string) (slog.Level, error) {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, errors.New("expected log level debug, info, warn or error")
	}
}

func (l Logging) Options() (logkit.Options, error) {
	r := l.Rotation
	const day = 24 * time.Hour
	if r.MaxFiles < 0 || r.MaxFiles > 1000 || r.MaxAgeDays < 0 || r.MaxAgeDays > int(math.MaxInt64/day) {
		return logkit.Options{}, errors.New("invalid logging rotation limits")
	}
	opts := logkit.Options{Component: "daemon", MaxFiles: r.MaxFiles, MaxAge: time.Duration(r.MaxAgeDays) * day}
	size, err := byteSize(r.MaxSize, "logging.rotation.max_size")
	if err != nil {
		return logkit.Options{}, err
	}
	opts.MaxSize = size
	level, err := LogLevel(l.Level)
	opts.Level = level
	return opts, err
}

func byteSize(value, field string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	raw := strings.ToUpper(value)
	digits := strings.TrimRight(raw, "BKMIG")
	factor := map[string]int64{"": 1, "B": 1, "KB": 1000, "MB": 1_000_000, "GB": 1_000_000_000, "KIB": 1 << 10, "MIB": 1 << 20, "GIB": 1 << 30}[raw[len(digits):]]
	size, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || factor == 0 || size <= 0 || size > math.MaxInt64/factor {
		return 0, errors.New("invalid " + field + ", expected bytes, KB, MB, GB, KiB, MiB or GiB")
	}
	return size * factor, nil
}
