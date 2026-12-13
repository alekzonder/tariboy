package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Keep the core's receipts across private database restarts. A page limit
// of one identifies probes. The actual loads in these tests use four.
type recoveryCore struct {
	t                    *testing.T
	dir                  string
	db                   *database
	done                 map[string]bool
	probes, loads, posts []string
	probe                func(string) error
	post                 func(string) error
}

func newRecoveryCore(t *testing.T) *recoveryCore {
	dir := privateDatabaseDir(t)
	holdRehearsalLock(t, dir)
	return &recoveryCore{t: t, dir: dir, db: openTestDatabase(t, dir), done: make(map[string]bool)}
}

func (c *recoveryCore) verifyPair(ctx context.Context) error {
	c.checkConnections(ctx)
	return nil
}

func (c *recoveryCore) reopen() {
	c.db = reopenHandoverDB(c.t, c.db, c.dir)
	c.probes, c.loads, c.posts = nil, nil, nil
	c.probe, c.post = nil, nil
}

func (c *recoveryCore) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := c.db.writer.Exec(query, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *recoveryCore) checkConnections(ctx context.Context) {
	c.t.Helper()
	if ctx.Err() != nil || c.db.writer.Stats().InUse != 0 || c.db.reader.Stats().InUse != 0 {
		c.t.Fatal("core call after cancellation or with an open connection")
	}
}

func (c *recoveryCore) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	c.checkConnections(ctx)
	return []modproto.AgentView{}, nil
}

func (c *recoveryCore) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	c.checkConnections(ctx)
	if after != 0 {
		c.t.Fatal("unexpected continuation")
	}
	if limit == 1 {
		c.probes = append(c.probes, table)
		if c.probe != nil {
			if err := c.probe(table); err != nil {
				return modproto.HandoverResponse{}, err
			}
		}
	} else {
		if limit != 4 {
			c.t.Fatalf("unexpected page limit %d", limit)
		}
		checkSchemaRows(c.t, c.db.reader, "SELECT name FROM sqlite_schema WHERE type='trigger'")
		c.loads = append(c.loads, table)
	}
	page := modproto.HandoverResponse{Done: c.done[table], Rows: []map[string]any{}}
	if !page.Done {
		page.Sequence = new(int64)
	}
	return page, nil
}

func (c *recoveryCore) HandoverDone(ctx context.Context, table string) error {
	c.checkConnections(ctx)
	checkSchemaRows(c.t, c.db.reader, "SELECT singleton FROM handover_ready", "1")
	checkSchemaRows(c.t, c.db.reader, "SELECT count(*) FROM sqlite_schema WHERE type='trigger'", "8")
	index := slices.Index(handoverTables, table)
	checkSchemaRows(c.t, c.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables[:index]...)
	c.posts = append(c.posts, table)
	if c.post != nil {
		if err := c.post(table); err != nil {
			return err
		}
	}
	c.done[table] = true
	return nil
}

func (c *recoveryCore) resume() {
	c.t.Helper()
	if err := c.db.resumeHandover(c.t.Context(), c, 4, c.verifyPair); err != nil {
		c.t.Fatal(err)
	}
	checkSchemaRows(c.t, c.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables...)
}

func (c *recoveryCore) reject() {
	c.t.Helper()
	err := c.db.resumeHandover(c.t.Context(), c, 4, c.verifyPair)
	if err == nil || strings.Contains(err.Error(), "private") || len(c.posts) != 0 {
		c.t.Fatalf("unsafe startup: err=%v, confirmations=%v", err, c.posts)
	}
}

func TestHandoverRecoveryAfterEveryTable(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	if err := c.db.importHandover(t.Context(), modkit.Env{}, 4, c.verifyPair); err == nil {
		t.Fatal("missing SDK client accepted")
	}
	// Each run imports one more table and finds a conflicting core
	// receipt at the next one. Restart with the original frozen source.
	for i, table := range handoverTables {
		if i+1 == len(handoverTables) {
			if err := c.db.loadHandoverTable(t.Context(), c, table, 4); err != nil {
				t.Fatal(err)
			}
		} else {
			next := handoverTables[i+1]
			c.done[next] = true
			c.reject()
			delete(c.done, next)
			if !slices.Equal(c.probes, handoverTables[:i]) || !slices.Equal(c.loads, []string{table, next}) {
				t.Fatalf("resume at %s: probes=%v loads=%v", table, c.probes, c.loads)
			}
		}
		c.reopen()
		checkSchemaRows(t, c.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=0 ORDER BY rowid", handoverTables[:i+1]...)
		checkSchemaRows(t, c.db.reader, "SELECT name FROM sqlite_schema WHERE type='trigger'")
		checkSchemaRows(t, c.db.reader, "SELECT singleton FROM handover_ready")
	}
	c.resume()
	if !slices.Equal(c.probes, handoverTables) || len(c.loads) != 0 || !slices.Equal(c.posts, handoverTables) {
		t.Fatalf("final resume: probes=%v loads=%v posts=%v", c.probes, c.loads, c.posts)
	}
}

func TestHandoverRecoveryUnready(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	for _, table := range handoverTables[:5] {
		if err := c.db.loadHandoverTable(t.Context(), c, table, 4); err != nil {
			t.Fatal(err)
		}
	}
	c.reopen()
	for _, table := range handoverTables[:3] {
		c.done[table] = true
	}
	c.reject()
	if len(c.loads) != 0 {
		t.Fatal("continued import after core accepted handover")
	}
	clear(c.done)
	for _, change := range []struct{ apply, undo string }{
		{"DELETE FROM handover_tables WHERE table_name='task_queues'", "INSERT INTO handover_tables(table_name) VALUES('task_queues')"},
		{"INSERT INTO handover_tables(table_name) VALUES('private')", "DELETE FROM handover_tables WHERE table_name='private'"},
		{"UPDATE handover_tables SET confirmed=1", "UPDATE handover_tables SET confirmed=0"},
		{"CREATE TABLE handover_stage_tasks(id INTEGER)", "DROP TABLE handover_stage_tasks"},
		{"CREATE TABLE HANDOVER_STAGE_tasks(id INTEGER)", "DROP TABLE HANDOVER_STAGE_tasks"},
		{"CREATE TRIGGER early AFTER INSERT ON tasks BEGIN SELECT 1; END", "DROP TRIGGER early"},
	} {
		c.exec(change.apply)
		c.reopen()
		c.reject()
		if len(c.probes)+len(c.loads) > 0 {
			t.Fatalf("called core for inconsistent local state after %s", change.apply)
		}
		c.exec(change.undo)
	}
}

func TestHandoverRecoveryFinalizeRollback(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	for _, table := range handoverTables {
		if err := c.db.loadHandoverTable(t.Context(), c, table, 4); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []struct{ apply, undo string }{
		{"PRAGMA foreign_keys=OFF; INSERT INTO task_queue_owners VALUES('absent','private'); PRAGMA foreign_keys=ON", "DELETE FROM task_queue_owners"},
		{"PRAGMA ignore_check_constraints=ON; INSERT INTO task_queues(prefix,name,created_at,updated_at,revision) VALUES('Q','private','','',0); PRAGMA ignore_check_constraints=OFF", "DELETE FROM task_queues"},
	} {
		c.exec(change.apply)
		c.reopen()
		c.reject()
		c.reopen()
		checkSchemaRows(t, c.db.reader, "SELECT name FROM sqlite_schema WHERE type='trigger'")
		checkSchemaRows(t, c.db.reader, "SELECT singleton FROM handover_ready")
		c.exec(change.undo)
	}
	c.resume()
}

func TestHandoverRecoveryReady(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	c.resume()
	c.exec("INSERT INTO task_event_cursor VALUES('newer',123)")
	c.reopen()
	c.resume()
	if !slices.Equal(c.probes, handoverTables) || len(c.loads)+len(c.posts) > 0 {
		t.Fatal("repeated a completed handover")
	}
	checkSchemaRows(t, c.db.reader, "SELECT seq FROM task_event_cursor WHERE name='newer'", "123")
	for _, table := range handoverTables {
		c.exec("DELETE FROM handover_tables WHERE table_name=?", table)
		c.reopen()
		c.reject()
		if len(c.probes)+len(c.loads) > 0 {
			t.Fatalf("called core without local mark for %s", table)
		}
		c.exec("INSERT INTO handover_tables VALUES(?,1)", table)
	}
	delete(c.done, "task_artifacts")
	c.reopen()
	c.reject()
	checkSchemaRows(t, c.db.reader, "SELECT seq FROM task_event_cursor WHERE name='newer'", "123")
	c.done["task_artifacts"] = true
	c.exec("UPDATE handover_tables SET confirmed=0 WHERE table_name='tasks'")
	c.reopen()
	c.reject()
	if len(c.probes) > 0 {
		t.Fatal("accepted gap in confirmed prefix")
	}
	c.exec("UPDATE handover_tables SET confirmed=1")
	c.exec("CREATE TABLE handover_stage_tasks(id INTEGER)")
	c.reopen()
	c.reject()
	c.exec("DROP TABLE handover_stage_tasks")
	c.exec("DROP TRIGGER tasks_started_at")
	c.reopen()
	c.reject()
	c.exec("CREATE TRIGGER tasks_started_at AFTER UPDATE OF status ON tasks BEGIN SELECT 1; END")
	c.reopen()
	c.reject()
}

func TestHandoverRecoveryRemoteHistory(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	c.post = func(table string) error {
		if table == handoverTables[4] {
			return errors.New("private")
		}
		return nil
	}
	if err := c.db.resumeHandover(t.Context(), c, 4, c.verifyPair); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("partial confirmation: %v", err)
	}
	c.reopen()
	checkSchemaRows(t, c.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables[:4]...)
	delete(c.done, handoverTables[2])
	c.reject()
	c.done[handoverTables[2]] = true
	c.done["task_artifacts"] = true
	c.reopen()
	c.reject()
	delete(c.done, "task_artifacts")
	c.reopen()
	c.resume()
	if !slices.Equal(c.probes, handoverTables) || !slices.Equal(c.posts, handoverTables[4:]) {
		t.Fatalf("probes=%v posts=%v", c.probes, c.posts)
	}
}

func TestHandoverRecoveryAmbiguousPost(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"lost reply", "cancel", "local write failure"} {
		t.Run(mode, func(t *testing.T) {
			c := newRecoveryCore(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.post = func(table string) error {
				if table != handoverTables[3] {
					return nil
				}
				c.done[table] = true
				switch mode {
				case "lost reply":
					return errors.New("private")
				case "cancel":
					cancel()
				case "local write failure":
					c.exec("PRAGMA query_only=ON")
				}
				return nil
			}
			err := c.db.resumeHandover(ctx, c, 4, c.verifyPair)
			if err == nil || strings.Contains(err.Error(), "private") || !slices.Equal(c.posts, handoverTables[:4]) {
				t.Fatalf("ambiguous response: err=%v posts=%v", err, c.posts)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation lost: %v", err)
			}
			c.reopen()
			checkSchemaRows(t, c.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables[:3]...)
			c.resume()
			if !slices.Equal(c.probes, handoverTables) || !slices.Equal(c.posts, handoverTables[3:]) {
				t.Fatalf("ambiguous resume: probes=%v posts=%v", c.probes, c.posts)
			}
		})
	}
}

// Keep the envelope complete but drop or change the counter or cursor.
type invalidProbe struct {
	*recoveryCore
	table string
	page  modproto.HandoverResponse
}

func (c invalidProbe) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	page, err := c.recoveryCore.Handover(ctx, table, after, limit)
	if table == c.table {
		page = c.page
	}
	return page, err
}

func TestHandoverRecoveryProbeCounter(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	c.post = func(string) error { return errors.New("stop after local ready") }
	if err := c.db.resumeHandover(t.Context(), c, 4, c.verifyPair); err == nil {
		t.Fatal("ignored failed POST")
	}
	const large = 9007199254740993
	comment := map[string]any{"id": json.Number("9007199254740993")}
	empty := []map[string]any{}
	for _, tc := range []struct {
		name, table string
		page        modproto.HandoverResponse
	}{
		{"missing counter", "task_comments", modproto.HandoverResponse{Rows: empty}},
		{"negative counter", "tasks", taskPage(0, -1, empty...)},
		{"unexpected counter", "task_queues", taskPage(0, 1, empty...)},
		{"counter below cursor", "task_comments", taskPage(large, 0, comment)},
		{"cursor differs from id", "task_comments", taskPage(1, large, comment)},
		{"cursor differs from sequence", "task_events", taskPage(1, 12, map[string]any{"sequence": json.Number("2")})},
	} {
		c.reopen()
		core := invalidProbe{c, tc.table, tc.page}
		if err := c.db.resumeHandover(t.Context(), core, 4, c.verifyPair); err == nil || len(c.posts) != 0 {
			t.Fatalf("%s: accepted invalid probe for %s, sent %d confirmations", tc.name, tc.table, len(c.posts))
		}
		if len(c.probes) == 0 || c.probes[len(c.probes)-1] != tc.table {
			t.Fatalf("%s: did not stop at %s", tc.name, tc.table)
		}
	}
}

func TestHandoverRecoveryProbeErrors(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	c.post = func(string) error { return errors.New("stop after local ready") }
	if err := c.db.resumeHandover(t.Context(), c, 4, c.verifyPair); err == nil {
		t.Fatal("ignored failed POST")
	}
	c.reopen()
	conflict := &modkit.CoreError{Status: http.StatusConflict, Code: modproto.CodeHandoverRestarted}
	c.probe = func(string) error { return conflict }
	c.reject()
	if len(c.probes) != 3 {
		t.Fatalf("got %d probes", len(c.probes))
	}
	c.reopen()
	c.probe = func(string) error { return errors.New("private") }
	c.reject()
	if len(c.probes) != 1 {
		t.Fatal("retried ordinary failure")
	}
	c.reopen()
	c.probe = func(string) error {
		if len(c.probes)%3 != 0 {
			return conflict
		}
		return nil
	}
	c.resume()
	if len(c.probes) != 3*len(handoverTables) {
		t.Fatalf("got %d probes", len(c.probes))
	}
}
