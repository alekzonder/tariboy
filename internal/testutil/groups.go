package testutil

import (
	"context"

	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

// GroupSnapshot serves an immutable Groups read for Module API fixtures.
func GroupSnapshot(groups ...groupproto.Group) groupproto.Services {
	return groupproto.Services{Call: func(ctx context.Context, module, service string, in, out any) error {
		if module != "groups" || service != groupproto.SnapshotService {
			return protocol.ModuleUnavailable(module)
		}
		out.(*groupproto.Snapshot).Groups = groups
		return nil
	}}
}
