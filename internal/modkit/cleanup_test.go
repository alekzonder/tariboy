package modkit

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestWarnCleanup(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	WarnCleanup(log, "ignored", nil)
	for _, err := range []error{fs.ErrNotExist, syscall.ESRCH, os.ErrClosed, os.ErrProcessDone, net.ErrClosed, sql.ErrTxDone} {
		WarnCleanup(log, "ignored", fmt.Errorf("wrapped: %w", err))
	}
	WarnCleanup(log, "cleanup failed", errors.New("busy"), "path", "file", "attempt", 2)
	if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `level=WARN msg="cleanup failed" path=file attempt=2 err=busy`) {
		t.Fatalf("unexpected warnings: %s", got)
	}
}

func TestWarnCleanupDefaultLogger(t *testing.T) {
	// Sequential because this changes the process-wide logger.
	defer slog.SetDefault(slog.Default())
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	WarnCleanup(nil, "cleanup", errors.New("busy"))
	if !strings.Contains(logs.String(), "level=WARN msg=cleanup err=busy") {
		t.Fatalf("default logger output: %s", logs.String())
	}
}
