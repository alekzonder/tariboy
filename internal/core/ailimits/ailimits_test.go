package ailimits

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func newStore(t *testing.T) (*Store, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st), st
}

// spend records one AI request of cost under the task and epic labels.
func spend(t *testing.T, st *store.Store, task, epic string, cost float64) {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_requests`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO ai_requests(id, ts, task_id, epic_id, cost_usd) VALUES (?, '2026-12-09T00:00:00Z', NULLIF(?, ''), NULLIF(?, ''), ?)`,
		fmt.Sprintf("r%d", n), task, epic, cost); err != nil {
		t.Fatal(err)
	}
}

func limit(id string, usd float64, values ...string) modproto.AILimit {
	return modproto.AILimit{ID: id, Label: "task_id", Values: values, LimitUSD: usd,
		Message: "budget of " + id + " is spent", Scope: "task " + id}
}

func replace(t *testing.T, s *Store, module string, limits ...modproto.AILimit) int {
	t.Helper()
	changed, err := s.Replace(module, limits)
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func count(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestReplaceTwiceChangesNothing: the same set a second time changes no
// limit; a changed message or a changed value set changes that limit only.
func TestReplaceTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	a, b := limit("task:a", 5, "A", "A.1"), limit("task:b", 3, "B")
	if got := replace(t, s, "tasks", a, b); got != 2 {
		t.Fatalf("first Replace changed %d; want 2", got)
	}
	if got := replace(t, s, "tasks", b, a); got != 0 {
		t.Fatalf("same set again changed %d; want 0", got)
	}
	reordered := limit("task:a", 5, "A.1", "A")
	if got := replace(t, s, "tasks", reordered, b); got != 0 {
		t.Fatalf("same values in another order changed %d; want 0", got)
	}
	b.Message = "another text"
	if got := replace(t, s, "tasks", a, b); got != 1 {
		t.Fatalf("changed message changed %d; want 1", got)
	}
	a.Values = []string{"A", "A.2"}
	if got := replace(t, s, "tasks", a, b); got != 1 {
		t.Fatalf("changed values changed %d; want 1", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limit_values WHERE limit_id = 'task:a' AND value = 'A.1'`); n != 0 {
		t.Fatalf("value A.1 kept after it left the limit")
	}
	if n := count(t, st, `SELECT n_values FROM ai_limits WHERE id = 'task:a'`); n != 2 {
		t.Fatalf("n_values = %d; want 2", n)
	}
}

// TestReplaceDeletesLimitLeftOut: a limit missing from the new set goes with
// its values; another module's limit of the same id stays.
func TestReplaceDeletesLimitLeftOut(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	replace(t, s, "tasks", limit("task:a", 5, "A"), limit("task:b", 3, "B"))
	replace(t, s, "other", limit("task:b", 1, "B"))
	if got := replace(t, s, "tasks", limit("task:a", 5, "A")); got != 1 {
		t.Fatalf("Replace without task:b changed %d; want 1", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limits WHERE module = 'tasks' AND id = 'task:b'`); n != 0 {
		t.Fatal("task:b kept")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limit_values WHERE module = 'tasks' AND limit_id = 'task:b'`); n != 0 {
		t.Fatal("values of task:b kept")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limit_values WHERE module = 'other' AND limit_id = 'task:b'`); n != 1 {
		t.Fatal("the other module's task:b lost its value")
	}
	if got := replace(t, s, "tasks"); got != 1 {
		t.Fatalf("empty Replace changed %d; want 1", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limits WHERE module = 'tasks'`); n != 0 {
		t.Fatal("an empty set kept limits")
	}
}

// TestCheckReturnsInnermostExhaustedLimit: three nested limits root ⊃ child ⊃
// leaf; a request of the leaf is refused by the exhausted limit with the
// fewest values, and Hit carries what its values spent.
func TestCheckReturnsInnermostExhaustedLimit(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	spend(t, st, "R", "", 3)
	spend(t, st, "C", "", 2)
	spend(t, st, "L", "", 1)
	spend(t, st, "X", "", 100) // outside every limit
	replace(t, s, "tasks",
		limit("task:r", 5, "R", "C", "L"), // spent 6: exhausted
		limit("task:c", 3, "C", "L"),      // spent 3: exhausted
		limit("task:l", 2, "L"),           // spent 1
	)
	hit, ok, err := s.Check("task_id", "L")
	if err != nil || !ok {
		t.Fatalf("Check(L) = %v, %v, %v; want a hit", hit, ok, err)
	}
	want := Hit{Module: "tasks", ID: "task:c", Message: "budget of task:c is spent", Scope: "task task:c", LimitUSD: 3, SpentUSD: 3}
	if hit != want {
		t.Fatalf("Check(L) = %+v; want %+v", hit, want)
	}
	hit, ok, err = s.Check("task_id", "R")
	if err != nil || !ok || hit.ID != "task:r" || hit.SpentUSD != 6 {
		t.Fatalf("Check(R) = %+v, %v, %v; want task:r spent 6", hit, ok, err)
	}
	replace(t, s, "tasks", limit("task:r", 50, "R", "C", "L"), limit("task:c", 30, "C", "L"), limit("task:l", 2, "L"))
	if hit, ok, err := s.Check("task_id", "L"); err != nil || ok {
		t.Fatalf("Check(L) under raised limits = %+v, %v, %v; want no hit", hit, ok, err)
	}
}

// TestCheckOrdersTiesByModuleAndID: two exhausted limits of as many values
// are ordered by module, then id.
func TestCheckOrdersTiesByModuleAndID(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	spend(t, st, "A", "", 2)
	replace(t, s, "zeta", limit("a", 1, "A"))
	replace(t, s, "alpha", limit("b", 1, "A"), limit("a", 1, "A"))
	hit, ok, err := s.Check("task_id", "A")
	if err != nil || !ok || hit.Module != "alpha" || hit.ID != "a" {
		t.Fatalf("Check(A) = %+v, %v, %v; want alpha/a", hit, ok, err)
	}
}

// TestCheckRoundsToMicroDollars: the sum is rounded to six decimals as the
// task budget was, so a sum equal to the limit after rounding is a hit and
// one micro-dollar below is not.
func TestCheckRoundsToMicroDollars(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	spend(t, st, "EQ", "", 0.2999999999)
	spend(t, st, "BELOW", "", 0.299999)
	replace(t, s, "tasks", limit("eq", 0.3, "EQ"), limit("below", 0.3, "BELOW"))
	if hit, ok, err := s.Check("task_id", "EQ"); err != nil || !ok || hit.SpentUSD != 0.3 {
		t.Fatalf("Check(EQ) = %+v, %v, %v; want a hit spent 0.3", hit, ok, err)
	}
	if hit, ok, err := s.Check("task_id", "BELOW"); err != nil || ok {
		t.Fatalf("Check(BELOW) = %+v, %v, %v; want no hit", hit, ok, err)
	}
}

// TestCheckValueInNoLimit: a value no limit holds, an empty value and a
// value under a limit of the other label are not hits.
func TestCheckValueInNoLimit(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	spend(t, st, "A", "A", 10)
	replace(t, s, "tasks", limit("a", 1, "A"))
	for _, tc := range []struct{ label, value string }{{"task_id", "B"}, {"task_id", ""}, {"epic_id", "A"}} {
		if hit, ok, err := s.Check(tc.label, tc.value); err != nil || ok {
			t.Errorf("Check(%s, %q) = %+v, %v, %v; want no hit", tc.label, tc.value, hit, ok, err)
		}
	}
}

// TestEpicLabelSumsEpicColumn: an epic_id limit sums the epic_id column, not
// task_id.
func TestEpicLabelSumsEpicColumn(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	spend(t, st, "E", "", 5)
	spend(t, st, "T-1", "E", 2)
	spend(t, st, "T-2", "E", 0.5)
	if got, err := s.Sum("epic_id", []string{"E"}); err != nil || got != 2.5 {
		t.Fatalf("Sum(epic_id, E) = %v, %v; want 2.5", got, err)
	}
	if got, err := s.Sum("task_id", []string{"E", "T-1"}); err != nil || got != 7 {
		t.Fatalf("Sum(task_id, E T-1) = %v, %v; want 7", got, err)
	}
	if got, err := s.Sum("task_id", nil); err != nil || got != 0 {
		t.Fatalf("Sum(task_id, none) = %v, %v; want 0", got, err)
	}
	epic := limit("epic:e", 2.5, "E")
	epic.Label = "epic_id"
	replace(t, s, "tasks", epic)
	hit, ok, err := s.Check("epic_id", "E")
	if err != nil || !ok || hit.ID != "epic:e" || hit.SpentUSD != 2.5 {
		t.Fatalf("Check(epic_id, E) = %+v, %v, %v; want epic:e spent 2.5", hit, ok, err)
	}
	if _, ok, err := s.Check("task_id", "E"); err != nil || ok {
		t.Fatalf("Check(task_id, E) under an epic limit = %v, %v; want no hit", ok, err)
	}
}

// TestUnknownLabelIsAnError: Check and Sum take only the two labels.
func TestUnknownLabelIsAnError(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	if _, _, err := s.Check("agent", "x"); err == nil {
		t.Error("Check with label agent passed")
	}
	if _, err := s.Sum("task_id; DROP TABLE ai_requests", []string{"x"}); err == nil {
		t.Error("Sum with a made-up label passed")
	}
}

// TestRemoveModuleLeavesOtherModules: RemoveModule drops one module's limits
// and values; Owners lists the modules that hold any.
func TestRemoveModuleLeavesOtherModules(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	replace(t, s, "tasks", limit("a", 1, "A"))
	replace(t, s, "other", limit("a", 1, "A"))
	if owners, err := s.Owners(); err != nil || !reflect.DeepEqual(owners, []string{"other", "tasks"}) {
		t.Fatalf("Owners = %v, %v; want other, tasks", owners, err)
	}
	if err := s.RemoveModule("tasks"); err != nil {
		t.Fatal(err)
	}
	if owners, err := s.Owners(); err != nil || !reflect.DeepEqual(owners, []string{"other"}) {
		t.Fatalf("Owners after RemoveModule = %v, %v; want other", owners, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limit_values WHERE module = 'tasks'`); n != 0 {
		t.Fatalf("%d values of tasks kept", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limit_values WHERE module = 'other'`); n != 1 {
		t.Fatalf("other has %d values; want 1", n)
	}
	// A value row without its limit row (a write cut short by hand) still
	// names its owner, so the start sweep can drop it.
	if _, err := st.DB.Exec(`INSERT INTO ai_limit_values(module, limit_id, value) VALUES ('stray', 'x', 'X')`); err != nil {
		t.Fatal(err)
	}
	if owners, err := s.Owners(); err != nil || !reflect.DeepEqual(owners, []string{"other", "stray"}) {
		t.Fatalf("Owners = %v, %v; want other, stray", owners, err)
	}
}

// TestValidateRefusesOutOfBounds: Validate names the field of each limit out
// of its bounds, and Replace stores nothing when one limit is invalid or two
// share an id.
func TestValidateRefusesOutOfBounds(t *testing.T) {
	t.Parallel()
	many := make([]string, MaxValues+1)
	for i := range many {
		many[i] = fmt.Sprintf("v%d", i)
	}
	tests := []struct {
		name  string
		edit  func(*modproto.AILimit)
		field string
	}{
		{"empty id", func(l *modproto.AILimit) { l.ID = "" }, "id"},
		{"upper-case id", func(l *modproto.AILimit) { l.ID = "Task" }, "id"},
		{"long id", func(l *modproto.AILimit) { l.ID = strings.Repeat("a", 65) }, "id"},
		{"unknown label", func(l *modproto.AILimit) { l.Label = "agent" }, "label"},
		{"no values", func(l *modproto.AILimit) { l.Values = nil }, "values"},
		{"too many values", func(l *modproto.AILimit) { l.Values = many }, "values"},
		{"empty value", func(l *modproto.AILimit) { l.Values = []string{"A", ""} }, "values"},
		{"long value", func(l *modproto.AILimit) { l.Values = []string{strings.Repeat("v", 129)} }, "values"},
		{"NaN", func(l *modproto.AILimit) { l.LimitUSD = math.NaN() }, "limit_usd"},
		{"+Inf", func(l *modproto.AILimit) { l.LimitUSD = math.Inf(1) }, "limit_usd"},
		{"zero", func(l *modproto.AILimit) { l.LimitUSD = 0 }, "limit_usd"},
		{"negative", func(l *modproto.AILimit) { l.LimitUSD = -1 }, "limit_usd"},
		{"empty message", func(l *modproto.AILimit) { l.Message = "" }, "message"},
		{"two-line message", func(l *modproto.AILimit) { l.Message = "a\nb" }, "message"},
		{"long message", func(l *modproto.AILimit) { l.Message = strings.Repeat("m", 201) }, "message"},
		{"empty scope", func(l *modproto.AILimit) { l.Scope = "" }, "scope"},
		{"scope with CR", func(l *modproto.AILimit) { l.Scope = "a\rb" }, "scope"},
		{"long scope", func(l *modproto.AILimit) { l.Scope = strings.Repeat("s", 101) }, "scope"},
	}
	s, st := newStore(t)
	for _, tc := range tests {
		l := limit("task:a", 1, "A")
		tc.edit(&l)
		err := Validate(l)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: Validate = %v; want ErrInvalid naming %s", tc.name, err, tc.field)
		}
		if _, err := s.Replace("tasks", []modproto.AILimit{limit("task:ok", 1, "B"), l}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Replace = %v; want ErrInvalid", tc.name, err)
		}
	}
	if _, err := s.Replace("tasks", []modproto.AILimit{limit("task:a", 1, "A"), limit("task:a", 2, "B")}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "task:a") {
		t.Errorf("duplicate id: Replace = %v; want ErrInvalid naming task:a", err)
	}
	if _, err := s.Replace("", []modproto.AILimit{limit("task:a", 1, "A")}); err == nil {
		t.Error("Replace without a module passed")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM ai_limits`); n != 0 {
		t.Fatalf("%d limits stored by refused Replace calls", n)
	}
	edge := limit(strings.Repeat("a", 64), 1e-6, many[:MaxValues]...)
	edge.Values[0] = strings.Repeat("v", 128)
	edge.Message, edge.Scope = strings.Repeat("m", 200), strings.Repeat("s", 100)
	if err := Validate(edge); err != nil {
		t.Fatalf("limit at every upper bound refused: %v", err)
	}
	if MaxValues != 100000 {
		t.Fatalf("MaxValues = %d; want 100000", MaxValues)
	}
}

// TestReplaceDuplicateValuesCountOnce: a value listed twice is stored once
// and counted once in n_values.
func TestReplaceDuplicateValuesCountOnce(t *testing.T) {
	t.Parallel()
	s, st := newStore(t)
	replace(t, s, "tasks", limit("a", 1, "A", "B", "A"))
	if n := count(t, st, `SELECT n_values FROM ai_limits WHERE id = 'a'`); n != 2 {
		t.Fatalf("n_values = %d; want 2", n)
	}
	if got := replace(t, s, "tasks", limit("a", 1, "B", "A")); got != 0 {
		t.Fatalf("same set without the duplicate changed %d; want 0", got)
	}
}

// TestQueryPlansUseIndexes: the lookup of a value's limits searches
// idx_ai_limit_values_value and the sum of a task_id limit searches
// idx_ai_requests_task_cost, so neither scans a table on the request path.
func TestQueryPlansUseIndexes(t *testing.T) {
	t.Parallel()
	_, st := newStore(t)
	plan := func(query string, args ...any) string {
		rows, err := st.DB.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, detail)
		}
		return strings.Join(lines, "\n")
	}
	if p := plan(candidatesQuery, "A", "task_id"); !strings.Contains(p, "idx_ai_limit_values_value") {
		t.Errorf("candidates plan does not use idx_ai_limit_values_value:\n%s", p)
	}
	if p := plan(limitSumQuery("task_id"), "tasks", "a"); !strings.Contains(p, "idx_ai_requests_task_cost") {
		t.Errorf("task_id sum plan does not use idx_ai_requests_task_cost:\n%s", p)
	}
	if p := plan(valuesSumQuery("task_id"), `["A"]`); !strings.Contains(p, "idx_ai_requests_task_cost") {
		t.Errorf("task_id Sum plan does not use idx_ai_requests_task_cost:\n%s", p)
	}
}
