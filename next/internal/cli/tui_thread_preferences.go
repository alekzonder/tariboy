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
	pending     map[threadPreferenceField]string
	LastHarness string                     `json:"lastHarness,omitempty"`
	Harnesses   map[string]harnessDefaults `json:"harnesses"`
}

type threadPreferenceField struct {
	harness string
	field   string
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
	if field != "harness" && !prefs.setField(harness, field, value) {
		return nil
	}
	prefs.LastHarness = harness
	if prefs.path == "" {
		return nil
	}
	key := threadPreferenceField{harness, field}
	if field != "harness" {
		if prefs.pending == nil {
			prefs.pending = make(map[threadPreferenceField]string)
		}
		prefs.pending[key] = value
	}
	if err := prefs.savePending(); err != nil {
		// A later edit must not replay a failed grant over another client's clear.
		if field == "permission_mode" && value == "full-access" {
			delete(prefs.pending, key)
		}
		return errors.New("could not save thread preferences")
	}
	prefs.pending = nil
	return nil
}

func (prefs *threadPreferences) setField(harness, field, value string) bool {
	choice := prefs.Harnesses[harness]
	switch field {
	case "model":
		choice.Model = value
	case "effort":
		choice.Effort = value
	case "permission_mode":
		choice.PermissionMode = value
	default:
		return false
	}
	if choice == (harnessDefaults{}) {
		delete(prefs.Harnesses, harness)
	} else {
		if prefs.Harnesses == nil {
			prefs.Harnesses = make(map[string]harnessDefaults)
		}
		prefs.Harnesses[harness] = choice
	}
	return true
}

func (prefs *threadPreferences) savePending() error {
	dir := filepath.Dir(prefs.path)
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	lock, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Lock the directory because replacing the JSON file changes its inode.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	saved := threadPreferences{path: prefs.path, Harnesses: make(map[string]harnessDefaults)}
	if err := saved.read(); err != nil {
		return err
	}
	for key, value := range prefs.pending {
		saved.setField(key.harness, key.field, value)
	}
	saved.LastHarness = prefs.LastHarness
	return saved.write()
}

func (prefs *threadPreferences) write() error {
	data, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	if len(data) > maxThreadPreferencesBytes {
		return errors.New("thread preferences exceed the file size limit")
	}
	f, err := os.CreateTemp(filepath.Dir(prefs.path), ".preferences-")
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
