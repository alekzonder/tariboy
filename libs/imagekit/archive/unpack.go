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

// Renderer keeps only the ordered prompt layers and runtime keys, without
// retaining skill files. Common keys include identity, workdir, messages,
// one-shot and user-prompt.
type Renderer struct {
	Runtime []string
	layers  []PromptLayer
}

func (img Image) Renderer() (Renderer, error) {
	byName := make(map[string][]byte, len(img.Members))
	for _, m := range img.Members {
		byName[m.Name] = m.Body
	}
	var r Renderer
	for _, e := range img.Template.Entries {
		layer := PromptLayer{Runtime: e.Runtime}
		if e.Kind == "runtime" {
			r.Runtime = append(r.Runtime, e.Runtime)
		} else {
			body, ok := byName[e.ArchivePath]
			if !ok {
				return Renderer{}, fmt.Errorf("prompt layer %s is missing", e.ArchivePath)
			}
			layer.Body = body
		}
		r.layers = append(r.layers, layer)
	}
	return r, nil
}

// Render inserts nonempty runtime values in template order. Each layer
// ends with a blank line. Standalone runs pass nil for file layers alone.
func (r Renderer) Render(values map[string]string) string {
	var out strings.Builder
	for _, layer := range r.layers {
		body := string(layer.Body)
		if layer.Runtime != "" {
			body = values[layer.Runtime]
			if body == "" {
				continue
			}
		}
		out.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	return out.String()
}
