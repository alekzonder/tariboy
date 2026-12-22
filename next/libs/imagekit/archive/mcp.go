package archive

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

type MCPServer struct {
	Name        string   `json:"name"`
	Command     string   `json:"command"`
	Args        []string `json:"args,omitempty"`
	ArchiveRoot string   `json:"archive_root"`
	TreeSHA256  string   `json:"tree_sha256"`
}

// The JSON decoder silently converts null elements of []string into empty arguments.
func (s *MCPServer) UnmarshalJSON(data []byte) error {
	type server MCPServer
	var wire struct {
		server
		Args []*string `json:"args"`
	}
	wire.Args = []*string{}
	if err := decodeStrict(data, &wire); err != nil || wire.Args == nil {
		return errors.New("invalid MCP metadata")
	}
	*s = MCPServer(wire.server)
	for _, arg := range wire.Args {
		if arg == nil {
			return errors.New("invalid MCP argument")
		}
		s.Args = append(s.Args, *arg)
	}
	return nil
}

type MCPTree struct {
	Server MCPServer
	Files  []skill.File
}

// AddMCP inherits whole server trees unless a local declaration replaces them.
func (img *Image) AddMCP(parent Image, local []MCPTree) error {
	if len(parent.Manifest.MCP)+len(local) == 0 {
		return nil
	}
	replaced := map[string]bool{}
	for _, tree := range local {
		replaced[tree.Server.Name] = true
	}
	for _, srv := range parent.Manifest.MCP {
		if replaced[srv.Name] {
			continue
		}
		img.Manifest.MCP = append(img.Manifest.MCP, srv)
		for _, m := range parent.Members {
			if strings.HasPrefix(m.Name, srv.ArchiveRoot+"/") {
				img.Members = append(img.Members, m)
			}
		}
	}
	for _, tree := range local {
		img.Manifest.MCP = append(img.Manifest.MCP, tree.Server)
		img.Members = append(img.Members, treeMembers(tree.Server.ArchiveRoot, tree.Files)...)
	}
	if err := checkMCPSize(img.Manifest.MCP); err != nil {
		return err
	}
	return sealManifest(&img.Manifest, img.Members)
}

// Leave room for absolute snapshot paths and quoting in the shim and native transports.
func checkMCPSize(servers []MCPServer) error {
	if len(servers) > tfile.MaxMCPServers {
		return errors.New("too many MCP servers")
	}
	b, err := json.Marshal(servers)
	if err != nil || len(b) > 16<<10 {
		return errors.New("MCP configuration exceeds 16 KiB")
	}
	return nil
}

func checkMCP(servers []MCPServer, members map[string]Member, want map[string]bool) error {
	if len(servers) == 0 {
		return nil
	}
	if err := checkMCPSize(servers); err != nil {
		return err
	}
	seen := map[string]bool{}
	var total int64
	for _, srv := range servers {
		if !tfile.ValidMCP(srv.Name, srv.Command, srv.Args) || srv.ArchiveRoot != "mcp/"+srv.Name || seen[srv.Name] {
			return errors.New("invalid MCP metadata")
		}
		seen[srv.Name] = true
		files := treeFiles(srv.ArchiveRoot, members, want)
		if len(files) > skill.MaxFilesPerSkill || members[srv.ArchiveRoot+"/"+srv.Command].Mode != modeExecutable {
			return errors.New("invalid MCP tree or missing executable command")
		}
		var size int64
		for _, f := range files {
			size += f.Size
			if !utf8.ValidString(f.RelativePath) || strings.HasPrefix(f.RelativePath, ".wh.") || strings.Contains(f.RelativePath, "/.wh.") || f.Size > skill.MaxFileBytes {
				return errors.New("invalid MCP file")
			}
		}
		total += size
		if size > skill.MaxSkillBytes || total > skill.MaxImageSkillBytes {
			return errors.New("oversized MCP tree")
		}
		hash, err := skill.TreeHash(files)
		if err != nil || hash != srv.TreeSHA256 {
			return errors.New("MCP tree hash mismatch")
		}
	}
	return nil
}
