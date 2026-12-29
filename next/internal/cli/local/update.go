package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/internal/release"
	"github.com/alekzonder/tariboy/next/internal/version"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

var UpdateCommand = func() ck.Command {
	type params struct {
		Target  string `json:"target"`
		Cleanup bool   `json:"cleanup"`
		Keep    int    `json:"keep"`
	}
	c, err := ck.Define[params]("update", ck.Local(), ck.Summary("Install a next server release"), ck.Description("Preserve the previous running or stopped state."), ck.Examples("tariboy update latest --cleanup"), ck.Related("rollback"),
		ck.Arg("target").Default("latest").Help("Release version or latest"),
		ck.Flag("cleanup").Help("Remove old releases after installation"),
		ck.Flag("keep").Help("Positive number of releases to retain with --cleanup (default 5)"))
	if err != nil {
		panic(err)
	}
	return c
}()

func UpdateRequest(args []string) (install.Request, error) {
	var r install.Request
	switch args[0] {
	case "_install":
		b := version.Current()
		if len(args) == 5 && args[1] == "source" && b.Channel == "source" && !b.Dirty && b.Revision == args[2] && args[3] != "" && filepath.IsAbs(args[4]) {
			r.Version = version.Version + "+g" + b.Revision
			r.SourceDir = filepath.Join(args[4], "new")
			r.Instance = args[3]
			return r, nil
		}
		if len(args) != 3 || args[1] != version.Version || args[2] == "" {
			return r, errors.New("invalid bootstrap version or directory")
		}
		r.Version, r.Directory = args[1], args[2]
	case "rollback":
		if len(args) != 1 {
			return r, errors.New("unexpected argument for rollback")
		}
		r.Rollback = true
	case "update":
		p, err := UpdateCommand.Parse(args[1:])
		if err != nil {
			return r, err
		}
		if target := p["target"].(string); target != "latest" {
			if !release.Valid(target) {
				return r, errors.New("expected latest or a next release version")
			}
			r.Version = target
		}
		r.Cleanup, _ = p["cleanup"].(bool)
		r.Keep = 5
		if n, ok := p["keep"].(int); ok {
			if n < 1 || !r.Cleanup {
				return r, errors.New("--keep requires --cleanup and a positive integer")
			}
			r.Keep = n
		}
	}
	return r, nil
}

func Update(ctx context.Context, c config.Config, flags []string, r install.Request, machine bool, out io.Writer) error {
	ctx, err := rootContext(ctx, c)
	if err != nil {
		return err
	}
	c.Context = ""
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
	daemon := &managedDaemon{settings: c, flags: flags}
	if r.SourceDir != "" {
		if _, _, err := daemon.Status(ctx); err != nil {
			return err
		}
		if daemon.last.Instance != r.Instance {
			return errors.New("daemon changed during build")
		}
		r.Backup = func() error {
			return exec.CommandContext(ctx, "cp", "-a", "--reflink=auto", "--", c.BaseDir, filepath.Join(filepath.Dir(r.SourceDir), "base")).Run()
		}
	}
	active, err := install.Apply(ctx, r, daemon)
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
	v := s.Version
	if s.Build.Channel == "source" {
		v += "+g" + s.Build.Revision
	}
	return s.PID, v, nil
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
	if !reflect.DeepEqual(current, d.settings) {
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
	_, err = launch(ctx, d.settings, d.flags, binary)
	return err
}

func (d *managedDaemon) Compatible(ctx context.Context, path string) error {
	if d.settings.Mode != "secure" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--auth-schema")
	cmd.Env = config.ChildEnv()
	out, err := cmd.Output()
	if err != nil || string(out) != "1\n" {
		return errors.New("release does not support secure authentication schema 1")
	}
	return nil
}
