package modkit

import (
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"syscall"
)

// WarnCleanup logs unexpected cleanup errors, ignoring resources already gone.
func WarnCleanup(log *slog.Logger, msg string, err error, args ...any) {
	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) ||
		errors.Is(err, os.ErrClosed) || errors.Is(err, os.ErrProcessDone) || errors.Is(err, net.ErrClosed) || errors.Is(err, sql.ErrTxDone) {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	log.Warn(msg, append(args, "err", err)...)
}
