package module

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/moduleproto/moduleconfig"
)

type Settings struct {
	Name        string                 `json:"name"`
	Enabled     bool                   `json:"enabled"`
	Revision    string                 `json:"revision"`
	Fields      []moduleconfig.Setting `json:"fields"`
	Unavailable bool                   `json:"unavailable"`
}

// Settings reserves the package through verification and any write, including for disabled modules.
func (h *Host) Settings(ctx context.Context, name, revision string, changes map[string]string) (Settings, error) {
	var out Settings
	if err := h.reserve(name); err != nil {
		return out, err
	}
	defer h.release(name)
	info, err := h.Inspect(ctx, name)
	if err != nil {
		return out, err
	}
	if info.Manifest.Assets["config"] == "" {
		return out, fs.ErrNotExist
	}
	assets, err := h.verifyPackage(ctx, info.Manifest)
	if err != nil {
		return out, err
	}
	tree, err := moduleproto.ReadAssets(assets["config"])
	if err != nil {
		return out, err
	}
	raw, err := fs.ReadFile(tree, "schema.json")
	if err != nil {
		return out, err
	}
	base := filepath.Dir(h.root)
	file, err := moduleconfig.Open(base, name, raw)
	if err != nil {
		return out, err
	}
	defer file.Close()
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if changes != nil {
		if err = file.Configure(revision, changes); err != nil {
			return out, err
		}
	}
	out.Name, out.Enabled = name, info.Enabled
	out.Fields, out.Revision, err = file.Settings()
	for i, f := range out.Fields {
		out.Fields[i].Hint = strings.ReplaceAll(f.Hint, "$TARIBOY_BASE_DIR", base)
	}
	return out, err
}
