package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Unpack writes a validated image into an empty private directory.
func (img Image) Unpack(root string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	for _, m := range img.Members {
		if !filepath.IsLocal(m.Name) {
			return fmt.Errorf("unsafe member name %q", m.Name)
		}
		path := filepath.Join(root, m.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, werr := f.Write(m.Body)
		cerr := f.Close()
		if err := errors.Join(werr, cerr, os.Chmod(path, os.FileMode(m.Mode).Perm())); err != nil {
			return err
		}
	}
	return nil
}

// Renderer keeps the ordered prompt text without retaining skill files.
type Renderer struct{ prompt string }

func (img Image) Renderer() (Renderer, error) {
	byName := make(map[string][]byte, len(img.Members))
	for _, m := range img.Members {
		byName[m.Name] = m.Body
	}
	var out strings.Builder
	for _, e := range img.Template.Entries {
		body, ok := byName[e.ArchivePath]
		if !ok {
			return Renderer{}, fmt.Errorf("prompt layer %s is missing", e.ArchivePath)
		}
		out.Write(body)
		if len(body) == 0 || body[len(body)-1] != '\n' {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	return Renderer{out.String()}, nil
}

func (r Renderer) Render() string { return r.prompt }
