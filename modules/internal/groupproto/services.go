// Package groupproto defines the host-only services of Groups.
package groupproto

import (
	"context"

	"github.com/alekzonder/tariboy/sdk/protocol"
)

type Member struct {
	Name        string `json:"name"`
	Incarnation string `json:"incarnation"`
}

type Group struct {
	Name string `json:"name"`
	// Lead may name a future member. Authority requires a matching member identity.
	Lead      string   `json:"lead"`
	SharedDir string   `json:"shared_dir"`
	Members   []Member `json:"members"`
}

type Snapshot struct {
	Groups []Group `json:"groups"`
}

type Query struct{}

type Create struct {
	Name string `json:"name"`
	Lead string `json:"lead"`
}

type Membership struct {
	Name   string `json:"name"`
	Member Member `json:"member"`
}

type Rename struct {
	Name    string `json:"name"`
	NewName string `json:"new_name"`
}

type Remove struct {
	Name    string `json:"name"`
	Volumes bool   `json:"volumes"`
}

const (
	SnapshotService = "groups.snapshot"
	CreateService   = "groups.create"
	AssignService   = "groups.assign"
	LeaveService    = "groups.leave"
	SetLeadService  = "groups.lead.set"
	RenameService   = "groups.rename"
	RemoveService   = "groups.remove"
)

type Services struct {
	Call func(context.Context, string, string, any, any) error
}

func (s Services) call(ctx context.Context, service string, in any) (Snapshot, error) {
	var out Snapshot
	if s.Call == nil {
		return out, protocol.ModuleUnavailable("groups")
	}
	err := s.Call(ctx, "groups", service, in, &out)
	return out, err
}

func (s Services) Snapshot(ctx context.Context) (Snapshot, error) {
	return s.call(ctx, SnapshotService, Query{})
}

func (s Services) Create(ctx context.Context, name, lead string) (Snapshot, error) {
	return s.call(ctx, CreateService, Create{name, lead})
}

func (s Services) Assign(ctx context.Context, name string, member Member) (Snapshot, error) {
	return s.call(ctx, AssignService, Membership{name, member})
}

func (s Services) Leave(ctx context.Context, name string, member Member) (Snapshot, error) {
	return s.call(ctx, LeaveService, Membership{name, member})
}

func (s Services) SetLead(ctx context.Context, name string, member Member) (Snapshot, error) {
	return s.call(ctx, SetLeadService, Membership{name, member})
}

func (s Services) Rename(ctx context.Context, name, newName string) (Snapshot, error) {
	return s.call(ctx, RenameService, Rename{name, newName})
}

func (s Services) Remove(ctx context.Context, name string, volumes bool) (Snapshot, error) {
	return s.call(ctx, RemoveService, Remove{name, volumes})
}
