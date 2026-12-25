package core

import (
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/doug-martin/goqu/v9"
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

func latestIteration() *goqu.SelectDataset {
	return goqu.From("iterations").Select("data").Where(goqu.C("agent").Eq(goqu.I("agents.name"))).
		Order(goqu.C("rowid").Desc()).Limit(1)
}

func (s *Agents) Activity(ctx context.Context, after string) (AgentActivityPage, error) {
	page := AgentActivityPage{Items: []AgentActivity{}}
	db := s.r.store.DB
	if err := storage.Scan(ctx, db, goqu.From("events").Select(goqu.COALESCE(goqu.MAX("id"), 0)), &page.Revision); err != nil {
		return page, err
	}
	rows, err := goqu.New("sqlite3", db).From("agents").Prepared(true).
		Select("config", latestIteration()).Where(goqu.C("config").IsNotNull(), goqu.C("name").Gt(after)).
		Order(goqu.C("name").Asc()).Limit(101).Executor().QueryContext(ctx)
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
				ID: it.ID, ThreadID: it.ThreadID, Agent: it.Agent, Harness: it.Harness, ExecutionMode: it.ExecutionMode,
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
