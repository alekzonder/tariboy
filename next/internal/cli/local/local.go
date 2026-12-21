// Package local runs operator commands without module discovery.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/libs/authkit"
)

func Run(ctx context.Context, c config.Config, configArgs, args []string, machine bool, out io.Writer) error {
	enc := output.New(out, machine, false, nil)
	command := strings.Join(args, " ")
	if len(args) != len(strings.Fields(command)) {
		return errors.New("invalid local command")
	}
	switch command {
	case "paths":
		return enc.Encode(map[string]string{"config": c.File, "base_dir": c.BaseDir, "runtime_dir": c.RuntimeDir, "socket": c.Socket(), "pid_file": c.PIDFile(), "log": c.Log()})
	case "config show":
		return enc.Encode(c)
	case "config validate":
		if err := credentials(c); err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"valid": true})
	case "daemon logs":
		return Logs(ctx, c, nil, machine, out)
	case "doctor", "daemon status", "daemon start", "daemon stop", "daemon restart":
		if command != "daemon status" && command != "doctor" {
			unlock, err := install.Lock()
			if err != nil {
				return err
			}
			defer unlock()
		}
		state, err := control(ctx, c, configArgs, command)
		if err != nil {
			return err
		}
		if machine {
			return enc.Encode(state)
		}
		if state.PID == 0 {
			_, err = fmt.Fprintln(out, state.Status)
		} else {
			_, err = fmt.Fprintf(out, "running (pid %d, version %s)\n", state.PID, state.Version)
		}
		return err
	default:
		return fmt.Errorf("unknown local command %q", command)
	}
}

func credentials(c config.Config) error {
	if c.Mode == "secure" {
		store, err := authkit.Open(c.BaseDir, c.Auth)
		if err != nil {
			return errors.New("check secure authentication storage and initialization")
		}
		defer store.Close()
		if !c.AuthRecovery {
			if _, err = store.TLS(); err != nil {
				return errors.New("check server certificate, private key and client CA or use --auth-recovery")
			}
		}
	}
	if c.Listen != "" && c.Mode == "" {
		if _, err := config.ReadToken(c.TokenFile); err != nil {
			return fmt.Errorf("TCP token: %w", err)
		}
	}
	if c.Proxy.Enabled {
		if c.Proxy.OpenAIKeyFile == "" && c.Proxy.AnthropicKeyFile == "" {
			return errors.New("proxy requires a provider key file")
		}
		for _, path := range []string{c.Proxy.OpenAIKeyFile, c.Proxy.AnthropicKeyFile} {
			if path != "" {
				if _, err := config.ReadToken(path); err != nil {
					return fmt.Errorf("proxy key: %w", err)
				}
			}
		}
	}
	return nil
}

func preflight(c config.Config) (string, error) {
	if err := credentials(c); err != nil {
		return "", err
	}
	if _, err := config.Helper(c.ShimBin, "tariboy-shim"); err != nil {
		return "", err
	}
	if _, err := config.Helper(c.MailBin, "tariboy-mail"); err != nil {
		return "", err
	}
	return config.Helper("", "tariboyd")
}

func privateFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, fmt.Errorf("expected a private regular file at %s", path)
	}
	return f, nil
}
