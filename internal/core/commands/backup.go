package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func backupOne(c *dispatch.Ctx, name, out string, opts backup.Options) (BackupArchive, error) {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return BackupArchive{}, err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return BackupArchive{}, err
	}
	if c.Modules != nil {
		opts.Modules = c.Modules
	}
	man, err := backup.Build(f, c.Store, agentsDir(c), name, opts, time.Now)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// No partial archive stays behind.
		if rerr := os.Remove(out); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && c.Log != nil {
			c.Log.Warn("remove failed backup archive", "path", out, "err", rerr)
		}
		return BackupArchive{}, err
	}
	sum, size, err := sha256File(out)
	if err != nil {
		return BackupArchive{}, err
	}
	res := BackupArchive{Agent: man.Agent, Path: out, Bytes: size, SHA256: sum, SchemaVersion: man.SchemaVersion}
	if opts.IncludeSecrets {
		res.Warning = "secret values are included in this archive; store it securely"
	}
	return res, nil
}

// backupError keeps the code of a user error from the module data export
// (module_unavailable) and reports anything else as backup_failed.
func backupError(err error) error {
	var ue api.UserError
	if errors.As(err, &ue) {
		return ue
	}
	return api.UserError{Code: "backup_failed", Msg: err.Error()}
}

func backupCommand() dispatch.Command {
	return registry.WithResult[BackupResult](dispatch.Command{
		Path:    "backup",
		Summary: "Back up an agent (or 'all') to a portable tar.gz",
		Args: []registry.Arg{
			{Name: "target", Type: registry.String, Required: true, Help: "agent name, or 'all'"},
			{Name: "output", Flag: "output", Short: "o", Type: registry.String, Help: "output file (or dir for 'all')"},
			{Name: "include-workdir", Flag: "include-workdir", Type: registry.Bool, Help: "include the agent workdir (default off)"},
			{Name: "include-secrets", Flag: "include-secrets", Type: registry.Bool, Help: "include secret values (default masked)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/backup"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			target := p.String("target")
			if target == "" {
				return nil, api.UserError{Code: "missing_target", Msg: "target is required"}
			}
			opts := backup.Options{}
			opts.IncludeWorkdir = p.Bool("include-workdir")
			opts.IncludeSecrets = p.Bool("include-secrets")
			backupsDir := filepath.Join(c.BaseDir, "backups")
			ts := time.Now().UTC().Format("20060102T150405Z")
			if target == "all" {
				ags, err := agent.NewStore(c.Store).List()
				if err != nil {
					return nil, err
				}
				dir := p.String("output")
				if dir == "" {
					dir = backupsDir
				}
				var archives []BackupArchive
				for _, a := range ags {
					res, err := backupOne(c, a.Name, filepath.Join(dir, fmt.Sprintf("%s-%s.tar.gz", a.Name, ts)), opts)
					if err != nil {
						return nil, backupError(err)
					}
					archives = append(archives, res)
				}
				count := len(archives)
				return BackupResult{Archives: &archives, Count: &count}, nil
			}
			out := p.String("output")
			if out == "" {
				out = filepath.Join(backupsDir, fmt.Sprintf("%s-%s.tar.gz", target, ts))
			}
			res, err := backupOne(c, target, out, opts)
			if err != nil {
				return nil, backupError(err)
			}
			return BackupResult{Agent: res.Agent, Path: res.Path, Bytes: res.Bytes, SHA256: res.SHA256,
				SchemaVersion: res.SchemaVersion, Warning: res.Warning}, nil
		},
	})
}

func restoreCommand() dispatch.Command {
	return registry.WithResult[RestoreResult](dispatch.Command{
		Path:    "restore",
		Summary: "Restore an agent from a backup tar.gz (optionally under a new name)",
		Args: []registry.Arg{
			{Name: "file", Type: registry.String, Required: true, Help: "archive path (daemon-accessible)"},
			{Name: "name", Flag: "name", Type: registry.String, Help: "restore under a new agent name"},
			{Name: "force", Flag: "force", Short: "f", Type: registry.Bool, Help: "overwrite an existing agent"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/restore"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			file := p.String("file")
			if file == "" {
				return nil, api.UserError{Code: "missing_file", Msg: "file is required"}
			}
			f, err := os.Open(file)
			if err != nil {
				return nil, api.UserError{Code: "open_failed", Msg: err.Error()}
			}
			defer f.Close()
			opts := backup.RestoreOptions{
				NewName: p.String("name"), Force: p.Bool("force"),
				References: c.AgentReferences, Context: p.Ctx,
				BeginRestore: c.BeginRestore,
			}
			if c.Modules != nil {
				opts.Modules = c.Modules
			}
			// A failure after the core rows committed (unpacking the files, a
			// module import) is restore_failed too; its message says what was
			// restored.
			res, err := backup.Restore(f, c.Store, agentsDir(c), opts)
			if err != nil {
				return nil, api.UserError{Code: "restore_failed", Msg: err.Error()}
			}
			name := res.Agent
			if nn := p.String("name"); nn != "" {
				name = nn
			}
			return RestoreResult{Agent: name, SourceAgent: res.Agent, SchemaVersion: res.SchemaVersion,
				SkippedModules: res.Skipped}, nil
		},
	})
}
