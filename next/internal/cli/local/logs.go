package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/logkit"
)

var ErrLogFilter = errors.New("invalid log filter")

func Logs(ctx context.Context, c config.Config, params map[string]any, machine bool, out io.Writer) error {
	f := logkit.Filter{Level: slog.LevelDebug}
	f.Component, _ = params["component"].(string)
	f.RequestID, _ = params["request"].(string)
	f.Follow, _ = params["follow"].(bool)
	f.Tail, _ = params["tail"].(int)
	if f.Tail < 0 || f.Tail > 10000 {
		return fmt.Errorf("%w: --tail must be between 0 and 10000", ErrLogFilter)
	}
	if op, ok := params["operation"].(int64); ok {
		if op < 1 {
			return fmt.Errorf("%w: --operation requires a positive ID", ErrLogFilter)
		}
		f.OperationID = op
	}
	if level, ok := params["level"].(string); ok {
		l, err := config.LogLevel(level)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrLogFilter, err)
		}
		f.Level = l
	}
	if since, ok := params["since"].(string); ok {
		if d, err := time.ParseDuration(since); err == nil && d > 0 {
			f.Since = time.Now().Add(-d)
		} else if at, err := time.Parse(time.RFC3339, since); err == nil {
			f.Since = at
		} else {
			return fmt.Errorf("%w: --since requires an RFC3339 timestamp or positive duration such as 1h", ErrLogFilter)
		}
	}
	enc := json.NewEncoder(out)
	err := logkit.Read(ctx, c.Log(), f, func(r logkit.Record) error {
		if machine {
			return enc.Encode(r)
		}
		return printRecord(out, r)
	})
	if err != nil {
		return fmt.Errorf("read %s: %w", c.Log(), err)
	}
	return nil
}

func printRecord(out io.Writer, r logkit.Record) error {
	line := fmt.Sprintf("%s %s %s %s", r.Time.Format(time.RFC3339), r.Level, r.Component, r.Message)
	if r.RequestID != "" {
		line += " request_id=" + r.RequestID
	}
	if r.OperationID != 0 {
		line += fmt.Sprintf(" operation_id=%d", r.OperationID)
	}
	if r.Code != "" {
		line += " code=" + r.Code
	}
	_, err := fmt.Fprintln(out, line)
	return err
}
