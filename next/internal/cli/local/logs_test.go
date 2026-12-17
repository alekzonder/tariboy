package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/logkit"
)

func TestDaemonLogs(t *testing.T) {
	c := fixture(t)
	check(t, os.MkdirAll(filepath.Dir(c.Log()), 0700))
	log, err := logkit.Open(c.Log(), logkit.Options{MaxSize: 1, Component: "rpc"})
	check(t, err)
	defer log.Close()
	ctx, cancel := context.WithTimeout(logkit.WithIDs(t.Context(), "req", 42), 3*time.Second)
	defer cancel()
	log.Logger.WarnContext(ctx, "old")
	log.Logger.WarnContext(ctx, "one", "code", "rpc.example")
	log.Logger.InfoContext(ctx, "ignored")
	log.Logger.Warn("other")
	params := map[string]any{"tail": 1, "level": "warn", "component": "rpc", "request": "req", "operation": int64(42), "since": "1h"}
	var b bytes.Buffer
	check(t, Logs(ctx, c, params, false, &b))
	for _, want := range []string{"WARN", "rpc", "one", "req", "42", "rpc.example"} {
		if !strings.Contains(b.String(), want) || strings.Count(b.String(), "\n") != 1 {
			t.Fatal(b.String())
		}
	}
	params["follow"] = true
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() { err := Logs(ctx, c, params, true, writer); writer.CloseWithError(err); done <- err }()
	dec := json.NewDecoder(reader)
	for _, want := range []string{"one", "two"} {
		var record logkit.Record
		check(t, dec.Decode(&record))
		if record.Message != want || record.RequestID != "req" || record.OperationID != 42 {
			t.Fatal(record)
		}
		if want == "one" {
			log.Logger.WarnContext(ctx, "two")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInvalidLogFilter(t *testing.T) {
	c := fixture(t)
	for _, params := range []map[string]any{{"tail": 10001}, {"tail": -1}, {"operation": int64(0)}, {"since": "bad"}, {"level": "bad"}} {
		if err := Logs(t.Context(), c, params, false, io.Discard); !errors.Is(err, ErrLogFilter) {
			t.Error(params, err)
		}
	}
}
