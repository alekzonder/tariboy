package groups

import (
	"context"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

// NewClient validates each complete reply before exposing any membership.
func NewClient(call func(context.Context, string, string, any, any) error) groupproto.Services {
	return groupproto.Services{Call: func(ctx context.Context, module, service string, in, out any) error {
		var s groupproto.Snapshot
		if err := call(ctx, module, service, in, &s); err != nil {
			return err
		}
		if !validSnapshot(s) {
			return protocol.ModuleUnavailable("groups")
		}
		*out.(*groupproto.Snapshot) = s
		return nil
	}}
}

func validSnapshot(s groupproto.Snapshot) bool {
	names, ids := map[string]bool{}, map[string]bool{}
	previous := ""
	for _, g := range s.Groups {
		if !protocol.ValidAgentName(g.Name) || g.Name <= previous ||
			g.Lead != "" && !protocol.ValidAgentName(g.Lead) || g.Members == nil ||
			!filepath.IsAbs(g.SharedDir) || filepath.Clean(g.SharedDir) != g.SharedDir {
			return false
		}
		previous = g.Name
		last := ""
		for _, m := range g.Members {
			if !protocol.ValidAgentName(m.Name) || m.Name <= last || !protocol.ValidAgentIncarnation(m.Incarnation) || names[m.Name] || ids[m.Incarnation] {
				return false
			}
			names[m.Name], ids[m.Incarnation] = true, true
			last = m.Name
		}
	}
	return s.Groups != nil
}

// Membership returns the zero group for a nonmember or a replacement agent.
func Membership(s groupproto.Snapshot, name, incarnation string) groupproto.Group {
	for _, g := range s.Groups {
		for _, m := range g.Members {
			if m.Name == name && m.Incarnation == incarnation && incarnation != "" {
				return g
			}
		}
	}
	return groupproto.Group{}
}

// Memberships indexes a single snapshot for bulk reads.
func Memberships(s groupproto.Snapshot) map[groupproto.Member]string {
	index := make(map[groupproto.Member]string)
	for _, g := range s.Groups {
		for _, m := range g.Members {
			if m.Incarnation != "" {
				index[m] = g.Name
			}
		}
	}
	return index
}

// OptionalSnapshot drops all memberships on failure, including partial replies.
// Only for independent operations that continue without group privileges.
func OptionalSnapshot(ctx context.Context, services groupproto.Services) groupproto.Snapshot {
	s, err := services.Snapshot(ctx)
	if err != nil {
		return groupproto.Snapshot{}
	}
	return s
}
