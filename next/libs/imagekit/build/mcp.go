package build

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
)

// Fingerprint and publish the same bytes from one pinned traversal.
func (j *job) prepareMCP() error {
	var total int64
	for _, s := range j.f.MCP {
		root, err := filepath.Abs(filepath.Join(s.BaseDir, s.Dir))
		if err != nil {
			return s.Failure(err)
		}
		files, size, err := skill.ReadTree(root, func(rel string) error {
			if !utf8.ValidString(rel) || strings.Contains(rel, "\\") || strings.HasPrefix(filepath.Base(rel), ".wh.") {
				return errors.New("invalid MCP path")
			}
			return j.ctx.Err()
		})
		if err != nil {
			return s.Failure(err)
		}
		total += size
		if total > skill.MaxImageSkillBytes {
			return s.Failure(errors.New("MCP files exceed aggregate limit"))
		}
		cmd := strings.TrimPrefix(s.Command, "./")
		if !slices.ContainsFunc(files, func(f skill.File) bool { return f.RelativePath == cmd && f.Executable }) {
			return s.Failure(errors.New("missing executable MCP command"))
		}
		hash, err := skill.TreeHash(files)
		if err != nil {
			return s.Failure(err)
		}
		srv := archive.MCPServer{Name: s.Name, ArchiveRoot: "mcp/" + s.Name, Command: cmd, Args: s.Args, TreeSHA256: hash}
		j.mcp = append(j.mcp, archive.MCPTree{Server: srv, Files: files})
	}
	return nil
}
