package core

import (
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

// AgentActivityPage includes a revision so a watch on the first page also
// reports changes beyond its cursor.
type AgentActivityPage struct {
	Revision int64           `json:"revision"`
	Items    []AgentActivity `json:"items"`
	Next     string          `json:"next,omitempty"`
}

type AgentActivity struct {
	Agent  Agent      `json:"agent"`
	Latest *Iteration `json:"latest,omitempty"`
}

func (s *Agents) Activity(ctx context.Context, after string) (AgentActivityPage, error) {
	page := AgentActivityPage{Items: []AgentActivity{}}
	db := s.r.store.DB
	if err := db.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM events").Scan(&page.Revision); err != nil {
		return page, err
	}
	rows, err := db.QueryContext(ctx, `SELECT config,
 (SELECT data FROM iterations WHERE agent=agents.name ORDER BY rowid DESC LIMIT 1)
 FROM agents WHERE config IS NOT NULL AND name>? ORDER BY name LIMIT 101`, after)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	used := 1
	for rows.Next() {
		var config, data []byte
		if err := rows.Scan(&config, &data); err != nil {
			return page, err
		}
		var item AgentActivity
		if err := json.Unmarshal(config, &item.Agent); err != nil {
			return page, err
		}
		item.Agent.SetDefaults()
		if data != nil {
			var it Iteration
			if err := json.Unmarshal(data, &it); err != nil {
				return page, err
			}
			// Keep the summary small enough to accompany a maximum-size agent.
			item.Latest = &Iteration{
				ID: it.ID, Agent: it.Agent, Harness: it.Harness, ExecutionMode: it.ExecutionMode,
				Trigger: it.Trigger, Status: it.Status, Reason: it.Reason, Digest: it.Digest,
				StartedAt: it.StartedAt, EndedAt: it.EndedAt, ExitCode: it.ExitCode,
			}
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return page, err
		}
		used += len(encoded) + 1
		if n := len(page.Items); n == 100 || n > 0 && used > storage.PageBytes {
			page.Next = page.Items[n-1].Agent.Name
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
