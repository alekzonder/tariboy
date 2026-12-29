package service

import (
	"testing"
	"time"
)

func TestTelemetryRateLimit(t *testing.T) {
	var l BatchLimit
	for range 600 {
		if !l.Allow() {
			t.Fatal("early refusal")
		}
	}
	if l.Allow() {
		t.Fatal("unbounded telemetry")
	}
	l.until = time.Now().Add(-time.Second)
	if !l.Allow() {
		t.Fatal("rate limit persisted across windows")
	}
}
