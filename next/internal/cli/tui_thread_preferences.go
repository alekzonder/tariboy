package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
)

type threadPreferences struct {
	path        string
	LastHarness string                     `json:"lastHarness,omitempty"`
	Harnesses   map[string]harnessDefaults `json:"harnesses"`
}

type harnessDefaults struct {
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

const maxThreadPreferencesBytes = 1 << 20

func loadThreadPreferences(ctx context.Context, c config.Config) (threadPreferences, error) {
	prefs := threadPreferences{Harnesses: make(map[string]harnessDefaults)}
	if c.Context == "" {
		c.Context = "local"
	}
	cl, err := remote.Client(c)
	if err != nil {
		return prefs, errors.New("could not verify the thread preferences profile")
	}
	defer cl.Client.CloseIdleConnections()
	var identity api.OperatorIdentity
	if err := cl.Call(ctx, "daemon.identity", struct{}{}, &identity); err != nil {
		return prefs, errors.New("could not verify the thread preferences profile")
	}
	if strings.TrimSpace(identity.InstallationID) == "" || strings.TrimSpace(identity.PrincipalID) == "" {
		return prefs, nil
	}

	dir, err := os.UserConfigDir()
	if err != nil {
		return prefs, errors.New("could not locate the thread preferences directory")
	}
	target := cl.URL
	if target == "http://local/rpc" {
		target = c.BaseDir
	}
	scope, _ := json.Marshal([4]string{c.Context, target, identity.InstallationID, identity.PrincipalID})
	prefs.path = filepath.Join(dir, "tariboy-next", "tui", fmt.Sprintf("%x.json", sha256.Sum256(scope)))
	err = prefs.read()
	return prefs, err
}

func (prefs *threadPreferences) read() error {
	errRead := errors.New("could not read thread preferences")
	dir, err := os.Lstat(filepath.Dir(prefs.path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errRead
	}

	f, err := os.OpenFile(prefs.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errRead
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errRead
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return errRead
	}

	data, err := io.ReadAll(io.LimitReader(f, maxThreadPreferencesBytes+1))
	if err != nil {
		return errRead
	}
	var saved threadPreferences
	if len(data) <= maxThreadPreferencesBytes && json.Unmarshal(data, &saved) == nil {
		prefs.LastHarness = saved.LastHarness
		if saved.Harnesses != nil {
			prefs.Harnesses = saved.Harnesses
		}
	}
	return nil
}

func (prefs *threadPreferences) accept(harness, field, value string) error {
	if field != "harness" {
		choice := prefs.Harnesses[harness]
		switch field {
		case "model":
			choice.Model = value
		case "effort":
			choice.Effort = value
		case "permission_mode":
			choice.PermissionMode = value
		default:
			return nil
		}
		if choice == (harnessDefaults{}) {
			delete(prefs.Harnesses, harness)
		} else {
			if prefs.Harnesses == nil {
				prefs.Harnesses = make(map[string]harnessDefaults)
			}
			prefs.Harnesses[harness] = choice
		}
	}
	prefs.LastHarness = harness
	if prefs.path == "" {
		return nil
	}
	if err := prefs.write(); err != nil {
		return errors.New("could not save thread preferences")
	}
	return nil
}

func (prefs *threadPreferences) write() error {
	data, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	if len(data) > maxThreadPreferencesBytes {
		return errors.New("thread preferences exceed the file size limit")
	}
	dir := filepath.Dir(prefs.path)
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".preferences-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), prefs.path)
}
