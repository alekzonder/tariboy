package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/google/uuid"
)

// The runtime holds the base lock throughout initialization.
func installationID(base string) (string, error) {
	const prefix = "installation_"
	path := filepath.Join(base, "installation.id")
	id, err := config.ReadToken(path)
	if err == nil {
		u, err := uuid.Parse(strings.TrimPrefix(id, prefix))
		if err != nil || u.Version() != 4 || u.Variant() != uuid.RFC4122 || id != prefix+u.String() {
			return "", errors.New("invalid installation ID")
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("cannot read private installation ID")
	}

	f, err := os.CreateTemp(base, ".installation-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	id = prefix + uuid.NewString()
	_, err = f.WriteString(id + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return id, os.Rename(f.Name(), path)
}
