package mail

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/groupproto"
)

// SetGroupServices wires the trusted client before the mailbox starts serving.
func (m *Mail) SetGroupServices(services groupproto.Services) { m.groups = services }

// A delivery shares one lazy snapshot across expansion and instant checks.
// Keep the identities separate from targets so deduplication never drops a guard.
type delivery struct {
	*Mail
	snapshot *groupproto.Snapshot
	required map[string]string
}

func (d *delivery) loadGroups() error {
	if d.snapshot != nil {
		return nil
	}
	s, err := d.groups.Snapshot(context.Background())
	if err != nil {
		return err
	}
	d.snapshot = &s
	d.required = make(map[string]string)
	return nil
}

func (d *delivery) expandGroup(from, p, name string) ([]string, error) {
	if err := d.loadGroups(); err != nil {
		return nil, err
	}
	for _, g := range d.snapshot.Groups {
		if g.Name != name {
			continue
		}
		var out []string
		for _, member := range g.Members {
			if principal := agentPrincipal(member.Name); principal != from {
				out = append(out, principal)
				d.required[member.Name] = member.Incarnation
			}
		}
		if len(out) == 0 {
			return nil, newError(http.StatusBadRequest, "empty_group", "group %q has no member other than the sender", name)
		}
		return out, nil
	}
	return nil, errUnknownRecipient(p)
}

func (d *delivery) leadAllowed(from, recipient string) (bool, error) {
	sender := strings.TrimPrefix(from, "agent:")
	if sender == recipient {
		return false, nil
	}
	if err := d.loadGroups(); err != nil {
		return false, err
	}
	for _, g := range d.snapshot.Groups {
		if g.Lead != sender {
			continue
		}
		var leadID, recipientID string
		for _, m := range g.Members {
			switch m.Name {
			case sender:
				leadID = m.Incarnation
			case recipient:
				recipientID = m.Incarnation
			}
		}
		if leadID != "" && recipientID != "" {
			d.required[sender], d.required[recipient] = leadID, recipientID
			return true, nil
		}
	}
	return false, nil
}

func (d *delivery) verifyMembers(tx *sql.Tx) error {
	for name, expected := range d.required {
		a, found, err := agent.ModuleAgentTx(tx, name)
		if err != nil {
			return err
		}
		if !found || expected == "" || a.Incarnation != expected {
			return newError(http.StatusConflict, "group_member_changed", "group member %q changed during delivery", name)
		}
	}
	return nil
}
