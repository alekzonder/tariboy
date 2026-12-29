package shim

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestProcessTelemetry(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexec /bin/sleep 15\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const launch = "00-11111111111111111111111111111111-2222222222222222-01"
	const send = "00-33333333333333333333333333333333-4444444444444444-01"
	config := SessionConfig{SessionTarget: SessionTarget{Socket: filepath.Join(dir, "s"), Run: "private-run"}, Dir: dir,
		Config:    harnesskit.Config{CWD: dir, Harness: "stub", Mode: "exec", Bare: true, Env: append(os.Environ(), "TARIBOY_STUB_HARNESS="+stub)},
		Telemetry: &Telemetry{Policy: observe.Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"}, Traceparent: launch}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- runProcess(ctx, config) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	client := Dial(config.Socket)
	client.IterationID = config.Run
	for {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		if st, err := client.Status(); err == nil && st.PID > 0 {
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	client.Traceparent = send
	if err := client.SendKeys("private-input"); err == nil {
		t.Fatal("exec accepted input")
	}
	client.IterationID = "stale"
	if data := client.Drain(); len(data) != 0 {
		t.Fatal("drain allowed for stale run")
	}
	client.IterationID = config.Run
	data := client.Drain()
	if strings.Contains(string(data), "private") {
		t.Fatal("private data in records")
	}
	var records []struct {
		Name, Status string
		Parent       string `json:"parent_span_id"`
		Span         string `json:"span_id"`
	}
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	var launchSpan, harnessParent, sendParent string
	for _, rec := range records {
		switch rec.Name {
		case "shim.process.start":
			if rec.Parent != launch[36:52] {
				t.Fatal("missing launch parent")
			}
			launchSpan = rec.Span
		case "shim.harness.start":
			harnessParent = rec.Parent
		case "shim.process.send":
			if rec.Status != "ERROR" {
				t.Fatal("exec refusal not reported")
			}
			sendParent = rec.Parent
		}
	}
	if launchSpan == "" || launchSpan != harnessParent || sendParent != send[36:52] {
		t.Fatalf("missing parents: %s", data)
	}
	if _, err := client.Status(); err != nil {
		t.Fatal(err)
	}
	if data := client.Drain(); len(data) != 0 {
		t.Fatalf("unexpected poll records: %s", data)
	}
}

func TestProcessDrainRejectsWrongRun(t *testing.T) {
	host, peer := net.Pipe()
	defer host.Close()
	go func() {
		defer peer.Close()
		var q Request
		if json.NewDecoder(peer).Decode(&q) == nil {
			_ = json.NewEncoder(peer).Encode(Response{JSONRPC: "2.0", ID: q.ID, Result: json.RawMessage(`{"iteration_id":"other","records":[{}]}`)})
		}
	}()
	if data := (&Client{conn: host, IterationID: "expected"}).Drain(); len(data) != 0 {
		t.Fatal("mismatched reply")
	}
}
