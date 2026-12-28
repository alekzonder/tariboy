package image

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/google/go-containerregistry/pkg/authn"
)

func (s Store) credentialPath(host string) (string, error) {
	dir := filepath.Join(filepath.Dir(s.Dir), "registry")
	info, err := os.Lstat(dir)
	if err == nil && (!info.IsDir() || info.Mode().Perm()&0077 != 0) {
		return "", dk.New("image.registry_access", "Registry directory must be private")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return filepath.Join(dir, host+".json"), nil
}

func (s Store) registryAuth(host string) (authn.Authenticator, error) {
	path, err := s.credentialPath(host)
	if err != nil {
		return nil, err
	}
	data, err := fsafe.ReadFileNoFollow(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return authn.Anonymous, nil
	}
	var auth authn.Basic
	if err != nil || json.Unmarshal(data, &auth) != nil || auth.Username == "" || auth.Password == "" {
		return nil, dk.New("image.registry_access", "Cannot read registry credentials")
	}
	return &auth, nil
}

func (s Store) Login(ctx context.Context, input, user, password string) error {
	host, err := imgstore.RegistryHost(input)
	if err != nil {
		return err
	}
	if strings.TrimSpace(user) == "" || strings.ContainsAny(user, ":\r\n\x00") || password == "" || strings.ContainsAny(password, "\r\n\x00") || len(user)+len(password) > 8192 {
		return dk.New("image.registry_invalid", "Provide a registry username and password or token")
	}
	auth := &authn.Basic{Username: user, Password: password}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err = imgstore.VerifyRegistry(ctx, host, auth); err != nil {
		return err
	}
	path, err := s.credentialPath(host)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".login-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(auth)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s Store) Logout(input string) error {
	host, err := imgstore.RegistryHost(input)
	if err != nil {
		return err
	}
	path, err := s.credentialPath(host)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
