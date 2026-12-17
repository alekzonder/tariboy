package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/internal/release"
	"github.com/alekzonder/tariboy/next/internal/version"
)

func updateRequest(args []string) (install.Request, error) {
	var r install.Request
	switch args[0] {
	case "_install":
		if len(args) != 3 || args[1] != version.Version || args[2] == "" {
			return r, errors.New("invalid bootstrap version or directory")
		}
		r.Version, r.Directory = args[1], args[2]
	case "rollback":
		if len(args) != 1 {
			return r, errors.New("usage: tariboy rollback")
		}
		r.Rollback = true
	case "update":
		r.Keep = 5
		tail := args[1:]
		if len(tail) > 0 && tail[0] != "--cleanup" {
			if tail[0] != "latest" {
				if !release.Valid(tail[0]) {
					return r, errors.New("expected latest or a next release version")
				}
				r.Version = tail[0]
			}
			tail = tail[1:]
		}
		if len(tail) > 0 && tail[0] == "--cleanup" {
			r.Cleanup = true
			tail = tail[1:]
		}
		if r.Cleanup && len(tail) == 2 && tail[0] == "--keep" {
			n, err := strconv.Atoi(tail[1])
			if err != nil || n < 1 {
				return r, errors.New("--keep requires a positive integer")
			}
			r.Keep = n
			tail = nil
		}
		if len(tail) > 0 {
			return r, errors.New("usage: tariboy update [latest|VERSION] [--cleanup [--keep N]]")
		}
	}
	return r, nil
}

func update(ctx context.Context, c config.Config, flags, args []string, machine bool, out io.Writer) error {
	r, err := updateRequest(args)
	if err != nil {
		return err
	}
	unlock, err := install.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if r.Cleanup {
		r.Helpers, err = c.ExplicitHelpers()
		if err != nil {
			return err
		}
	}
	active, err := install.Apply(ctx, r, &managedDaemon{settings: c, flags: flags})
	if err != nil {
		return err
	}
	if machine {
		return json.NewEncoder(out).Encode(map[string]string{"version": active})
	}
	_, err = fmt.Fprintln(out, "Active next release", active)
	return err
}

type managedDaemon struct {
	settings config.Config
	flags    []string
	last     status
}

func (d *managedDaemon) Fingerprint() string { return d.settings.Fingerprint() }

func (d *managedDaemon) Status(ctx context.Context) (int, string, error) {
	s, err := probe(ctx, d.settings)
	if err != nil {
		return 0, "", err
	}
	if s.PID != 0 && (s.configHash == "" || s.configHash != d.Fingerprint()) {
		return 0, "", errors.New("daemon configuration differs, use its original launch settings or stop it explicitly")
	}
	d.last = s
	return s.PID, s.Version, nil
}

func (d *managedDaemon) Stop(ctx context.Context) error {
	if d.last.PID == 0 {
		return errors.New("no verified daemon to stop")
	}
	log, err := d.prepareRestart()
	if err != nil {
		return err
	}
	if err := log.Close(); err != nil {
		return err
	}
	// The RPC carries the instance nonce from the last successful probe.
	_, err = shutdown(ctx, d.settings, d.last)
	return err
}

func (d *managedDaemon) prepareRestart() (*os.File, error) {
	current, err := config.Load(d.flags)
	if err != nil {
		return nil, err
	}
	if current != d.settings {
		return nil, errors.New("launch settings changed during update")
	}
	if _, err := preflight(current); err != nil {
		return nil, err
	}
	return config.OpenLog(current)
}

func (d *managedDaemon) Start(ctx context.Context, binary string) error {
	log, err := d.prepareRestart()
	if err != nil {
		return err
	}
	defer log.Close()
	_, err = launch(ctx, d.settings, d.flags, binary, log)
	return err
}
