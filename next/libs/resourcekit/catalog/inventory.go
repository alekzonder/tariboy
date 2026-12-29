package library

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

// Inventory is private to the host and the granted provider. Only labels and opaque IDs leave it.
type Inventory struct {
	Home    map[string][]string    `json:"home"`
	Project []string               `json:"project"`
	Servers []harnesskit.NativeMCP `json:"servers"`
}
type InventoryQuery struct {
	Harness string `json:"harness,omitempty"`
	CWD     string `json:"cwd,omitempty"`
}

func Discover(env []string, q InventoryQuery) (Inventory, error) {
	if q.CWD != "" && !filepath.IsAbs(q.CWD) {
		return Inventory{}, errors.New("absolute working directory required")
	}
	if q.CWD != "" {
		q.CWD = filepath.Clean(q.CWD)
	}
	cfg := harnesskit.Config{Harness: q.Harness, CWD: q.CWD, Env: env}
	home, project := cfg.NativeSkillDirs()
	return Inventory{Home: home, Project: project, Servers: cfg.NativeMCP()}, nil
}

// These references identify declarations for mentions and per-thread switches.
// They never resolve to a file tree or an executable.
func serverSources(servers []harnesskit.NativeMCP, cwd string) []source {
	var out []source
	index := map[string]int{}
	for _, server := range servers {
		label := server.Harness + " · " + server.Scope
		if server.Plugin != "" {
			label += " · " + server.Plugin
		}
		scope := label
		if server.Scope == "project" || server.Scope == "local" {
			scope += "\x00" + filepath.Clean(cwd)
		}
		id := fmt.Sprintf("native:%x", sha256.Sum256([]byte(scope)))
		i, ok := index[id]
		if !ok {
			i = len(out)
			index[id] = i
			out = append(out, source{LibrarySource: LibrarySource{ID: id, Kind: "native", Harness: server.Harness, Name: label}})
		}
		ref := ResourceRef{SourceID: id, Kind: "mcp", Path: server.Name, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+server.Name+"\x00"+server.Transport+"\x00"+server.Status)))}
		out[i].servers = append(out[i].servers, LibraryEntry{Ref: ref, Name: server.Name, Description: server.Transport + " · " + label, Status: server.Status})
	}
	return out
}
