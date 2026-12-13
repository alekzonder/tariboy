package tasksmodule

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestHandoverPoolIdentities(t *testing.T) {
	// Sequential for the temporary legacy grant.
	h := newRehearsal(t)
	h.populate()
	h.seed(`INSERT INTO task_agent_pools VALUES(2,'TASK','others',1,'then','now');
		INSERT INTO task_agent_pool_members VALUES(2,'worker',1);
		INSERT INTO agents(name,image_ref) VALUES ('unused','bare');`)
	checkSchemaRows(t, h.core.Reader(), "SELECT enabled FROM agents WHERE name='worker'", "0")
	id := schemaRows(t, h.core.Reader(), "SELECT incarnation FROM agent_identities WHERE name='worker'")[0]
	h.beforePost = func() {
		var valid bool
		err := h.db.reader.QueryRow(`SELECT (SELECT count(*) FROM task_agent_pool_members)=2
			AND (SELECT count(*) FROM pool_member_identities)=1
			AND EXISTS(SELECT 1 FROM pool_member_identities WHERE agent='worker' AND incarnation=?)
			AND EXISTS(SELECT 1 FROM handover_ready)`, id).Scan(&valid)
		if err != nil || !valid {
			t.Errorf("membership not durable before first POST: %v", err)
		}
	}
	trace := h.transfer(4, "ack")
	if !slices.Equal(trace.posts, handoverTables[:7]) || trace.projections != 1 {
		t.Fatalf("first transfer: %+v", trace)
	}
	h.reopen()
	checkSchemaRows(t, h.db.reader, "SELECT agent||':'||incarnation FROM pool_member_identities", "worker:"+id)
	trace = h.transfer(4, "")
	if !slices.Equal(trace.posts, handoverTables[6:]) || trace.projections != 1 {
		t.Fatalf("resume: %+v", trace)
	}
	h.verify()
	checkSchemaRows(t, h.db.reader, "SELECT agent||':'||incarnation FROM pool_member_identities", "worker:"+id)
	// After confirmation a private edit is authoritative.
	h.privateExec("DELETE FROM task_agent_pool_members; DELETE FROM pool_member_identities")
	h.reopen()
	h.transfer(4, "")
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM pool_member_identities")
}

func (h *rehearsal) privateExec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.db.writer.Exec(query, args...); err != nil {
		h.t.Fatal(err)
	}
}

func TestHandoverPoolIdentityRollback(t *testing.T) {
	// Sequential for the temporary legacy grant.
	h := newRehearsal(t)
	h.populate()
	for _, fault := range []string{"omitted", "empty", "duplicate", "failed", "blob name", "interrupted"} {
		if fault == "blob name" {
			// The failed projection left every table loaded but not finalized.
			h.privateExec("UPDATE task_agent_pool_members SET agent=CAST(agent AS BLOB)")
		}
		if fault == "interrupted" {
			h.privateExec(`CREATE TEMP TRIGGER interrupt BEFORE INSERT ON handover_ready
				BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
		}
		h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
			switch fault {
			case "omitted":
				return views[:0], nil
			case "empty":
				views[0].Incarnation = ""
			case "duplicate":
				return append(views, views[0]), nil
			case "failed":
				return nil, errors.New("projection unavailable")
			}
			return views, nil
		}
		trace, err := h.tryTransfer(4, "")
		if err == nil || len(trace.posts) != 0 || trace.projections != 1 {
			t.Fatalf("%s: err=%v, trace=%+v", fault, err, trace)
		}
		h.reopen()
		checkSchemaRows(t, h.db.reader, "SELECT name FROM sqlite_schema WHERE type='trigger'")
		checkSchemaRows(t, h.db.reader, "SELECT singleton FROM handover_ready")
		checkSchemaRows(t, h.db.reader, "SELECT agent FROM pool_member_identities")
		if fault == "blob name" {
			h.privateExec("UPDATE task_agent_pool_members SET agent=CAST(agent AS TEXT)")
		}
	}
	h.project = nil
	h.transfer(4, "")
	h.verify()
}

func TestHandoverPoolIdentityRecovery(t *testing.T) {
	// Sequential for the temporary legacy grant.
	h := newRehearsal(t)
	h.populate()
	h.rejectUnverifiedTransfer()
	h.transfer(4, "ack")
	h.reopen()
	h.rejectUnverifiedTransfer()
	id := schemaRows(t, h.core.Reader(), "SELECT incarnation FROM agent_identities WHERE name='worker'")[0]
	for _, change := range []string{
		"DELETE FROM pool_member_identities",
		"PRAGMA ignore_check_constraints=ON; UPDATE pool_member_identities SET incarnation=''; PRAGMA ignore_check_constraints=OFF",
		"PRAGMA ignore_check_constraints=ON; UPDATE pool_member_identities SET incarnation=CAST(incarnation AS BLOB); PRAGMA ignore_check_constraints=OFF",
		"UPDATE pool_member_identities SET incarnation=lower(hex(randomblob(16)))",
		"INSERT INTO pool_member_identities VALUES ('extra',lower(hex(randomblob(16))))",
		"UPDATE task_agent_pool_members SET agent=CAST(agent AS BLOB); UPDATE pool_member_identities SET agent=CAST(agent AS BLOB)",
	} {
		h.privateExec(change)
		h.reopen()
		trace, err := h.tryTransfer(4, "")
		if err == nil || len(trace.posts) != 0 {
			t.Fatalf("after %s: err=%v, POSTs=%d", change, err, len(trace.posts))
		}
		h.privateExec("UPDATE task_agent_pool_members SET agent='worker'; DELETE FROM pool_member_identities; INSERT INTO pool_member_identities VALUES('worker',?)", id)
	}
	h.transfer(4, "")
	h.verify()
}

func (h *rehearsal) rejectUnverifiedTransfer() {
	h.t.Helper()
	verify := h.verifyPair
	for _, bad := range []func(context.Context) error{nil, func(context.Context) error { return errors.New("wrong pair") }} {
		h.verifyPair = bad
		trace, err := h.tryTransfer(4, "")
		if err == nil || len(trace.posts)+len(trace.gets)+trace.projections+trace.patches != 0 {
			h.t.Fatalf("unverified transfer: err=%v, trace=%+v", err, trace)
		}
	}
	h.verifyPair = verify
}

func TestHandoverCanceledPairVerification(t *testing.T) {
	t.Parallel()
	c := newRecoveryCore(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	verify := func(ctx context.Context) error { cancel(); return ctx.Err() }
	err := c.db.resumeHandover(ctx, c, 4, verify)
	if !errors.Is(err, context.Canceled) || len(c.probes)+len(c.loads)+len(c.posts) != 0 {
		t.Fatalf("transfer after cancellation: %v", err)
	}
}

func TestDatabaseSchemaPoolIdentity(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	const valid = "0123456789abcdef0123456789abcdef"
	const insert = "INSERT INTO pool_member_identities VALUES('a',?)"
	for _, id := range []any{nil, "", valid[:31], valid + "a", strings.ToUpper(valid), valid + "\x00", valid[:31] + "g", []byte(valid)} {
		if _, err := db.writer.Exec(insert, id); err == nil {
			t.Fatalf("accepted invalid identity %q", id)
		}
	}
	if _, err := db.writer.Exec(insert, valid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.writer.Exec(insert, valid); err == nil {
		t.Fatal("accepted duplicate member identity")
	}
}
