package aiproxy

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
)

// AgentBudget is the four independently configured USD limits for one agent.
// A zero limit means unlimited for that calendar window.
type AgentBudget struct {
	HourUSD, DayUSD, WeekUSD, MonthUSD float64
}

// AgentBudgetStatus joins one agent's configured limits with its current local
// calendar-window spend. Exhausted is ordered hour, day, week, month.
type AgentBudgetStatus struct {
	AgentBudget
	HourSpentUSD, DaySpentUSD, WeekSpentUSD, MonthSpentUSD float64
	Exhausted                                              []string
}

func validAgentBudget(b AgentBudget) error {
	for _, v := range []float64{b.HourUSD, b.DayUSD, b.WeekUSD, b.MonthUSD} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("agent budget limits must be finite non-negative USD values")
		}
	}
	return nil
}

// SetAgentBudget atomically saves all four limits after full validation.
func (s *Store) SetAgentBudget(agent string, b AgentBudget) error {
	if err := validAgentBudget(b); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO agent_budgets(agent_name,hour_usd,day_usd,week_usd,month_usd)
		VALUES (?,?,?,?,?) ON CONFLICT(agent_name) DO UPDATE SET
		hour_usd=excluded.hour_usd, day_usd=excluded.day_usd,
		week_usd=excluded.week_usd, month_usd=excluded.month_usd`,
		agent, b.HourUSD, b.DayUSD, b.WeekUSD, b.MonthUSD)
	return err
}

func (s *Store) ListAgentBudgetNames() ([]string, error) {
	rows, err := s.db.Query(`SELECT agent_name FROM agent_budgets WHERE hour_usd > 0 OR day_usd > 0 OR week_usd > 0 OR month_usd > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func localCalendarStarts(now time.Time) (hour, day, week, month time.Time) {
	loc := now.Location()
	hour = time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, loc)
	day = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	week = day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	month = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	return hour, day, week, month
}

// agentWindowSpendQuery sums one agent's hour, day, week and month spend in a
// single pass over the rows since the earliest window start. ts is
// store.TimeLayout text, so each window compares it directly; LIMIT -1 keeps
// SQLite from flattening the subquery so the index range is read once.
func agentWindowSpendQuery(agent string, now time.Time) (string, []any) {
	query, args := windowSpendQuery(now)
	query = `SELECT ` + query + ` FROM (
		SELECT ts, cost_usd FROM ai_requests WHERE agent=? AND ts>=? LIMIT -1)`
	return query, append(args[:4:4], agent, args[4])
}

// allAgentsWindowSpendQuery is agentWindowSpendQuery for every agent at once.
func allAgentsWindowSpendQuery(now time.Time) (string, []any) {
	sums, args := windowSpendQuery(now)
	return `SELECT agent, ` + sums + ` FROM (
		SELECT agent, ts, cost_usd FROM ai_requests WHERE ts>=? LIMIT -1) GROUP BY agent`, args
}

// windowSpendQuery returns the four window sums and their arguments: the
// window starts, then the earliest timestamp the inner query must read.
func windowSpendQuery(now time.Time) (string, []any) {
	hour, day, week, month := localCalendarStarts(now)
	earliest := week
	if month.Before(earliest) {
		earliest = month
	}
	const sum = `COALESCE(SUM(CASE WHEN ts>=? THEN cost_usd END),0)`
	args := []any{}
	for _, start := range []time.Time{hour, day, week, month} {
		args = append(args, store.FormatTime(start))
	}
	return sum + `,` + sum + `,` + sum + `,` + sum, append(args, store.FormatTime(earliest))
}

// AgentBudgetStatus returns zero limits for a missing row and derives spending
// from immutable request costs for the current local calendar periods.
func (s *Store) AgentBudgetStatus(agent string, now time.Time) (AgentBudgetStatus, error) {
	status := AgentBudgetStatus{}
	err := s.db.QueryRow(`SELECT hour_usd,day_usd,week_usd,month_usd FROM agent_budgets WHERE agent_name=?`, agent).
		Scan(&status.HourUSD, &status.DayUSD, &status.WeekUSD, &status.MonthUSD)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AgentBudgetStatus{}, err
	}
	query, args := agentWindowSpendQuery(agent, now)
	if err := s.db.QueryRow(query, args...).Scan(&status.HourSpentUSD, &status.DaySpentUSD,
		&status.WeekSpentUSD, &status.MonthSpentUSD); err != nil {
		return AgentBudgetStatus{}, err
	}
	status.finish()
	return status, nil
}

// AgentBudgetStatuses is AgentBudgetStatus for every agent in two queries; an
// agent with no budget row and no spending is absent from the map, which reads
// as the zero status.
func (s *Store) AgentBudgetStatuses(now time.Time) (map[string]AgentBudgetStatus, error) {
	out := map[string]AgentBudgetStatus{}
	rows, err := s.read.Query(`SELECT agent_name,hour_usd,day_usd,week_usd,month_usd FROM agent_budgets`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var st AgentBudgetStatus
		if err := rows.Scan(&name, &st.HourUSD, &st.DayUSD, &st.WeekUSD, &st.MonthUSD); err != nil {
			rows.Close()
			return nil, err
		}
		out[name] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	query, args := allAgentsWindowSpendQuery(now)
	rows, err = s.read.Query(query, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var hour, day, week, month float64
		if err := rows.Scan(&name, &hour, &day, &week, &month); err != nil {
			rows.Close()
			return nil, err
		}
		st := out[name]
		st.HourSpentUSD, st.DaySpentUSD, st.WeekSpentUSD, st.MonthSpentUSD = hour, day, week, month
		out[name] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for name, st := range out {
		st.finish()
		out[name] = st
	}
	return out, nil
}

// finish rounds the spending and lists the windows whose limit is reached.
func (status *AgentBudgetStatus) finish() {
	for _, spent := range []*float64{&status.HourSpentUSD, &status.DaySpentUSD, &status.WeekSpentUSD, &status.MonthSpentUSD} {
		*spent = roundCost(*spent)
	}
	for _, window := range []struct {
		name         string
		limit, spent float64
	}{
		{"hour", status.HourUSD, status.HourSpentUSD}, {"day", status.DayUSD, status.DaySpentUSD},
		{"week", status.WeekUSD, status.WeekSpentUSD}, {"month", status.MonthUSD, status.MonthSpentUSD},
	} {
		if window.limit > 0 && window.spent >= window.limit {
			status.Exhausted = append(status.Exhausted, window.name)
		}
	}
}

type Budget struct {
	Scope     string // agent:<name> | group:<g> | global
	LimitUSD  float64
	PeriodS   int
	Mode      string // warn | block
	CreatedAt string
}

func (s *Store) SetBudget(b Budget) error {
	if b.Mode == "" {
		b.Mode = "warn"
	}
	if b.PeriodS == 0 {
		b.PeriodS = 86400
	}
	_, err := s.db.Exec(`INSERT INTO budgets(scope, limit_usd, period_s, mode)
		VALUES (?,?,?,?)
		ON CONFLICT(scope) DO UPDATE SET limit_usd=excluded.limit_usd,
			period_s=excluded.period_s, mode=excluded.mode`,
		b.Scope, b.LimitUSD, b.PeriodS, b.Mode)
	return err
}

func (s *Store) ListBudgets() ([]Budget, error) {
	rows, err := s.db.Query(`SELECT scope, limit_usd, period_s, mode, created_at FROM budgets ORDER BY scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := rows.Scan(&b.Scope, &b.LimitUSD, &b.PeriodS, &b.Mode, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetBudget(scope string) (Budget, bool, error) {
	var b Budget
	err := s.db.QueryRow(`SELECT scope, limit_usd, period_s, mode, created_at FROM budgets WHERE scope=?`,
		scope).Scan(&b.Scope, &b.LimitUSD, &b.PeriodS, &b.Mode, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Budget{}, false, nil
	}
	return b, err == nil, err
}

func (s *Store) DeleteBudget(scope string) error {
	_, err := s.db.Exec(`DELETE FROM budgets WHERE scope=?`, scope)
	return err
}

// Decision is the outcome of a budget check for one scope.
type Decision struct {
	Unavailable bool
	Over        bool
	Mode        string
	Scope       string
	LimitUSD    float64
	SpentUSD    float64
	Exhausted   []string
}

// BudgetCache caches rolling agent and global spend. Group membership and
// limits can change between refreshes, so Check evaluates group spend live.
type BudgetCache struct {
	store   *Store
	clock   func() time.Time
	mu      sync.RWMutex
	decided map[string]Decision // scope -> decision
	agents  map[string]Decision // agent -> calendar budget decision
}

func NewBudgetCache(s *Store, clock func() time.Time) *BudgetCache {
	if clock == nil {
		clock = time.Now
	}
	return &BudgetCache{store: s, clock: clock, decided: map[string]Decision{}, agents: map[string]Decision{}}
}

func (c *BudgetCache) Refresh() error {
	budgets, err := c.store.ListBudgets()
	if err != nil {
		return err
	}
	agentNames, err := c.store.ListAgentBudgetNames()
	if err != nil {
		return err
	}
	now := c.clock()
	next := map[string]Decision{}
	nextAgents := map[string]Decision{}
	for _, b := range budgets {
		since := now.Add(-time.Duration(b.PeriodS) * time.Second)
		var spent float64
		switch {
		case b.Scope == "global":
			spent, err = c.store.CostSince("", since)
		case len(b.Scope) > 6 && b.Scope[:6] == "agent:":
			spent, err = c.store.CostSince(b.Scope[6:], since)
		default:
			continue
		}
		if err != nil {
			return err
		}
		next[b.Scope] = Decision{Over: spent >= b.LimitUSD, Mode: b.Mode, Scope: b.Scope,
			LimitUSD: b.LimitUSD, SpentUSD: spent}
	}
	for _, agent := range agentNames {
		status, err := c.store.AgentBudgetStatus(agent, now)
		if err != nil {
			return err
		}
		if len(status.Exhausted) > 0 {
			nextAgents[agent] = Decision{Over: true, Mode: "block", Scope: "agent:" + agent,
				LimitUSD: 0, SpentUSD: 0, Exhausted: status.Exhausted}
		}
	}
	c.mu.Lock()
	c.decided = next
	c.agents = nextAgents
	c.mu.Unlock()
	return nil
}

// Check returns the worst applicable decision for an agent across its agent,
// group and global scopes. block beats warn. A non-over agent scope still
// yields a group/global block if either is over.
func (c *BudgetCache) Check(agent string, group *RequestGroup) Decision {
	// Agent calendar limits must become effective as soon as costs or limits
	// are persisted. Keep the periodic cache for rolling global/agent budgets,
	// but derive the agent-specific decision from durable accounting here.
	liveAgent := Decision{}
	liveAgentKnown := false
	if status, err := c.store.AgentBudgetStatus(agent, c.clock()); err == nil {
		liveAgentKnown = true
		if len(status.Exhausted) > 0 {
			liveAgent = Decision{Over: true, Mode: "block", Scope: "agent:" + agent, Exhausted: status.Exhausted}
		}
	}

	groupDecision := c.checkGroup(group)
	c.mu.RLock()
	defer c.mu.RUnlock()
	worst := Decision{}
	if liveAgent.Over {
		worst = liveAgent
	} else if !liveAgentKnown {
		// If durable accounting is unavailable, retain the last cached block
		// rather than accidentally allowing a request through on a DB fault.
		if d, ok := c.agents[agent]; ok {
			worst = d
		}
	}
	for _, d := range []Decision{c.decided["agent:"+agent], c.decided["global"], groupDecision} {
		if d.Over && (!worst.Over || worst.Mode != "block" && d.Mode == "block") {
			worst = d
		}
	}
	return worst
}

func (c *BudgetCache) checkGroup(group *RequestGroup) Decision {
	if group != nil && group.ID == "" {
		return Decision{}
	}
	unavailable := Decision{Over: true, Mode: "block", Unavailable: true, Scope: "group:*"}
	if group == nil {
		// Without membership, any configured hard group limit may apply.
		var scope string
		err := c.store.db.QueryRow(`SELECT scope FROM budgets WHERE scope GLOB 'group:*' AND mode='block' ORDER BY scope LIMIT 1`).Scan(&scope)
		if errors.Is(err, sql.ErrNoRows) {
			return Decision{}
		}
		if err == nil {
			unavailable.Scope = scope
		}
		return unavailable
	}
	scope := "group:" + group.ID
	unavailable.Scope = scope
	b, ok, err := c.store.GetBudget(scope)
	if err != nil {
		return unavailable
	}
	if !ok {
		return Decision{}
	}
	spent, err := c.store.GroupCostSince(group.Members, c.clock().Add(-time.Duration(b.PeriodS)*time.Second))
	if err != nil {
		if b.Mode == "block" {
			return unavailable
		}
		return Decision{}
	}
	return Decision{Scope: scope, Mode: b.Mode, LimitUSD: b.LimitUSD, SpentUSD: spent, Over: spent >= b.LimitUSD}
}
