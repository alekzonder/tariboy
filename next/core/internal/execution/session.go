package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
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
	return launch(ctx, s, nil)
}

func launch(ctx context.Context, s SessionSpec, iteration *Spec) error {
	if s.ShimBin == "" || s.Run == "" || s.Owner == "" || !filepath.IsAbs(s.Dir) || !filepath.IsAbs(s.Socket) {
		return harnesskit.ErrInvalid
	}
	session := harnesskit.DescribeMode(s.Config.Mode).Session
	s.Config.Env = s.Env
	if s.ProxyURL != "" {
		s.Config.Proxy = &harnesskit.Proxy{BaseURL: s.ProxyURL}
	}
	if err := s.preflight(ctx); err != nil {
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
	if !session {
		if err := os.MkdirAll(filepath.Join(s.Dir, "logs"), 0700); err != nil {
			return err
		}
	}
	if iteration != nil {
		first := !session || iteration.SessionID == "" && iteration.ForkSessionID == ""
		prompt, err := s.Config.PrepareImage(ctx, s.Dir, iteration.Prompt, first, iteration.Image)
		if err != nil {
			return err
		}
		if session {
			s.Prompt = prompt
		}
	}
	data, err := json.Marshal(s.SessionConfig)
	if err != nil {
		return err
	}
	cmd := exec.Command(s.ShimBin, "session")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = s.Config.Env
	if !session {
		cmd.Dir = s.Config.CWD
	}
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

func (s SessionSpec) preflight(ctx context.Context) error {
	if s.Config.Proxy == nil && harnesskit.DescribeMode(s.Config.Mode).Session {
		return s.Config.Validate(ctx)
	}
	caps, err := harnesskit.Preflight(ctx, s.Config)
	if s.Config.Proxy != nil && (err != nil || caps.Proxy != harnesskit.Supported) {
		return routeError(caps, err)
	}
	return err
}

// Only catalog fields and the parsed numeric version are public.
func routeError(c harnesskit.Capabilities, err error) error {
	if c.Harness == "" {
		return harnesskit.ErrUnsupported
	}
	version := c.Version
	if version == "" {
		version = "unknown"
	}
	reason := "proxy route requires version " + c.VerifiedVersion
	switch {
	case c.VerifiedVersion == "":
		reason = "no verified proxy route"
	case err == harnesskit.ErrInvalid && c.RequiresProxyModel:
		reason = "check proxy settings and supply an unqualified model"
	case err == harnesskit.ErrInvalid:
		reason = "invalid proxy settings"
	case !c.Installed:
		reason = "CLI unavailable"
	case c.Version == "":
		reason = "cannot verify proxy route for required version " + c.VerifiedVersion
	}
	return diagnostickit.New("proxy.route", fmt.Sprintf("%s %s version %s: %s", c.Harness, c.Mode, version, reason))
}
