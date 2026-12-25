package thread

import (
	"context"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/doug-martin/goqu/v9"
)

type PageParams struct {
	Limit      int    `json:"limit,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Query      string `json:"query,omitempty"`
	AnchorTime string `json:"anchor_time,omitempty"`
	AnchorID   string `json:"anchor_id,omitempty"`
	Inclusive  bool   `json:"inclusive,omitempty"`
}

type Page struct {
	Items               []Metadata
	Total, Offset, Rank int
	Projects            []string
}

// Save writes UTC RFC3339Nano. Removing the trailing Z keeps shorter fractional
// parts before their extensions in byte order, without rounding to milliseconds.
var updated = goqu.L("rtrim(json_extract(CAST(metadata AS TEXT), '$.updated_at'), 'Z')")

func (p PageParams) anchor() (string, error) {
	if p.Offset < 0 || p.Limit < 0 || p.Limit > 40 {
		return "", harnesskit.ErrInvalid
	}
	if p.AnchorTime == "" && p.AnchorID == "" && !p.Inclusive {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339Nano, p.AnchorTime)
	if err != nil || p.AnchorID == "" {
		return "", harnesskit.ErrInvalid
	}
	return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z"), nil
}

func (s *Store) Page(ctx context.Context, p PageParams) (Page, error) {
	var page Page
	anchor, err := p.anchor()
	if err != nil {
		return page, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	base := standaloneSessions(tx.From("threads").Prepared(true))
	err = base.Select("cwd").GroupBy("cwd").Order(goqu.MAX(updated).Desc(), goqu.C("cwd").Asc()).Limit(4).ScanValsContext(ctx, &page.Projects)
	if err != nil {
		return page, err
	}
	if q := strings.TrimSpace(p.Query); q != "" {
		base = base.Where(goqu.Or(
			goqu.L("instr(lower(cwd),lower(?))>0", q),
			goqu.L("instr(lower(json_extract(CAST(metadata AS TEXT), '$.title')),lower(?))>0", q),
			goqu.L("instr(lower(json_extract(CAST(metadata AS TEXT), '$.native_title')),lower(?))>0", q),
		))
	}
	total, err := base.CountContext(ctx)
	if err != nil {
		return page, err
	}
	page.Total = int(total)
	page.Offset = p.Offset
	limit := p.Limit
	if limit == 0 {
		limit = 20
	}
	if anchor != "" {
		before := goqu.C("id").Lt(p.AnchorID)
		if p.Inclusive {
			before = goqu.C("id").Lte(p.AnchorID)
		}
		rank, err := base.Where(goqu.Or(updated.Gt(anchor), goqu.And(updated.Eq(anchor), before))).CountContext(ctx)
		if err != nil {
			return page, err
		}
		page.Rank = int(rank)
		page.Offset = max(0, page.Rank-limit)
		limit += page.Rank - page.Offset
	}
	page.Items, err = readMetadata(ctx, base.Select("metadata").Order(updated.Desc(), goqu.C("id").Asc()).Limit(uint(limit)).Offset(uint(page.Offset)))
	return page, err
}

// AwaitingApproval limits live status requests to shims with observed permissions.
func (s *Store) AwaitingApproval(ctx context.Context) ([]Metadata, error) {
	return readMetadata(ctx, standaloneSessions(s.db.From("threads").Prepared(true)).Select("metadata").
		Where(goqu.C("run").Neq(""), goqu.L("json_extract(CAST(metadata AS TEXT), '$.status') = ?", "permission")).
		Order(updated.Desc(), goqu.C("id").Asc()))
}
