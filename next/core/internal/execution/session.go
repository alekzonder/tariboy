package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type SessionSpec struct {
	shim.SessionConfig
	ShimBin string
	Env     []string
}

// The inherited lock spans fork through result publication. Stdin carries
// private bootstrap data once, independently of the daemon's lifetime.
func LaunchSession(ctx context.Context, s SessionSpec) error {
	if s.Run == "" || s.Owner == "" || !filepath.IsAbs(s.Dir) || !filepath.IsAbs(s.Socket) {
		return harnesskit.ErrInvalid
	}
	if err := s.Config.Validate(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.Dir, "shim.lock"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return err
	}
	data, err := json.Marshal(s.SessionConfig)
	if err != nil {
		return err
	}
	cmd := exec.Command(s.ShimBin, "session")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = s.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{lock}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
