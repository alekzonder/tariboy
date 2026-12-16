package scheduler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/recurrence"
	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

// Archive contains only the portable state. A restored agent has a new
// incarnation and receives fresh revisions and occurrence IDs.
type Archive struct {
	Owner     p.Owner  `json:"owner"`
	Rule      string   `json:"rule"`
	RulePhase string   `json:"rule_phase"`
	HeldAt    string   `json:"held_at"`
	Letters   []Letter `json:"letters"`
}

type Letter struct {
	Schedule Schedule `json:"schedule"`
	Phase    string   `json:"phase"`
}

var errArchive = errors.New("invalid calendar archive")

func decodeArchive(req protocol.ImportRequest) (Archive, error) {
	old := req.OldName
	if old == "" {
		old = req.Agent
	}
	if !protocol.ValidAgentName(old) || !protocol.ValidAgentName(req.Agent) {
		return Archive{}, errArchive
	}
	var a Archive
	if len(req.Data) > 0 {
		dec := json.NewDecoder(bytes.NewReader(req.Data))
		dec.DisallowUnknownFields()
		if !json.Valid(req.Data) || dec.Decode(&a) != nil || a.Owner.Agent != old || !protocol.ValidAgentIncarnation(a.Owner.Incarnation) || a.Letters == nil {
			return Archive{}, errArchive
		}
	} else {
		a.Owner.Agent = old
		if err := a.previous(req.LegacyTables); err != nil {
			return Archive{}, err
		}
	}
	if err := a.validateRule(); err != nil {
		return Archive{}, err
	}
	ids := map[string]bool{}
	for i := range a.Letters {
		v := &a.Letters[i]
		if ids[v.Schedule.ID] || v.validate(a.Owner) != nil {
			return Archive{}, errArchive
		}
		ids[v.Schedule.ID] = true
	}
	return a, nil
}

func (a *Archive) previous(tables map[string][]map[string]any) error {
	for table := range tables {
		if table != "schedules" && table != "rules" {
			return errArchive
		}
	}
	if len(tables["rules"]) > 1 {
		return errArchive
	}
	for _, r := range tables["rules"] {
		text, ok := r["spec"].(string)
		if !ok || len(r) != 2 || r["agent"] != a.Owner.Agent {
			return errArchive
		}
		a.Rule = text
	}
	for _, row := range tables["schedules"] {
		var v Schedule
		for k, value := range row {
			switch k {
			case "correlation_id":
				if value != nil && value != "" {
					return errArchive
				}
			case "enabled":
				if _, ok := value.(string); ok {
					return errArchive
				}
				switch fmt.Sprint(value) {
				case "1":
					v.Enabled = true
				case "0":
				default:
					return errArchive
				}
			case "id", "agent", "kind", "spec", "recipient", "channel", "message_template", "next_fire_at", "created_at":
				if _, ok := value.(string); !ok {
					return errArchive
				}
			default:
				return fmt.Errorf("schedules: unexpected column %q", k)
			}
		}
		if _, ok := row["enabled"]; !ok {
			return errArchive
		}
		v.ID, _ = row["id"].(string)
		v.Agent, _ = row["agent"].(string)
		v.Kind, _ = row["kind"].(string)
		v.Spec, _ = row["spec"].(string)
		v.Recipient, _ = row["recipient"].(string)
		v.Channel, _ = row["channel"].(string)
		v.MessageTemplate, _ = row["message_template"].(string)
		v.NextFireAt, _ = row["next_fire_at"].(string)
		v.CreatedAt, _ = row["created_at"].(string)
		a.Letters = append(a.Letters, Letter{Schedule: v})
	}
	return nil
}

func (a Archive) validateRule() error {
	if a.Rule != "" {
		if _, err := recurrence.NormalizeRRule(a.Rule, time.Time{}, time.Local); err != nil {
			return errArchive
		}
	}
	switch a.RulePhase {
	case "", "expired":
		if a.HeldAt != "" {
			return errArchive
		}
	case "held", "done", "canceled":
		if _, err := modkit.ParseStoredTime(a.HeldAt); err != nil || !strings.Contains(";"+a.Rule+";", ";COUNT=1;") {
			return errArchive
		}
	default:
		return errArchive
	}
	return nil
}

func (l *Letter) validate(o p.Owner) error {
	v := &l.Schedule
	if v.Agent != o.Agent || v.Incarnation != o.Incarnation || strings.TrimSpace(v.ID) == "" || v.Recipient == "" && v.Channel == "" {
		return errArchive
	}
	for _, field := range []*string{&v.NextFireAt, &v.CreatedAt} {
		normalized, ok := modkit.NormalizeTimeValue(*field)
		if !ok || normalized == "" {
			return errArchive
		}
		*field = normalized
	}
	if l.Phase != "" && (v.Kind != "oneshot" || v.Enabled || l.Phase != "held" && l.Phase != "done" && l.Phase != "canceled") {
		return errArchive
	}
	switch v.Kind {
	case "oneshot":
		_, err := modkit.ParseInputTime(v.Spec)
		return err
	case "cron":
		_, err := recurrence.ParseCron(v.Spec)
		return err
	}
	return errArchive
}
