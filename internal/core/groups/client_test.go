package groups

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestInvalidSnapshot(t *testing.T) {
	t.Parallel()
	v := groupproto.Member{Name: "alice", Incarnation: "1234567890abcdef1234567890abcdef"}
	group := groupproto.Group{Name: "crew", Members: []groupproto.Member{v}, SharedDir: "/dir"}
	other := group
	other.Name = "team"
	for _, list := range [][]groupproto.Group{nil, {group, other}, {{Name: "crew", SharedDir: "/dir"}}, {{Name: "crew", Members: []groupproto.Member{v}}}} {
		client := NewClient(testutil.GroupSnapshot(list...).Call)
		if s, err := client.Snapshot(t.Context()); err == nil || s.Groups != nil {
			t.Fatalf("invalid projection: %+v %v", s, err)
		}
	}
	client := NewClient(testutil.GroupSnapshot(group).Call)
	if _, err := client.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
}
