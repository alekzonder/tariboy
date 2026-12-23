package operationkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func setup(t *testing.T, p Policy) (*Store, *Manager) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "core.db"))
	check(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { check(t, db.Close()) })
	s, err := Open(db, filepath.Join(t.TempDir(), "operations"), p)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	m := NewManager(s)
	t.Cleanup(func() { check(t, m.Shutdown(context.Background())) })
	return s, m
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func spec() Spec {
	return Spec{Kind: "build", ProjectLog: func(e Event) Event { e.Message = strings.ReplaceAll(e.Message, "SECRET", "clean"); return e }, ProjectResult: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }}
}

func wait(t *testing.T, m *Manager, id int64, status string) Operation {
	t.Helper()
	ch, stop := m.Subscribe()
	defer stop()
	timeout := time.After(5 * time.Second)
	for {
		op, err := m.store.Get(t.Context(), id)
		check(t, err)
		if op.Status == status {
			return op
		}
		select {
		case <-ch:
		case <-timeout:
			t.Fatalf("expected %s, have %+v", status, op)
		}
	}
}

func TestLifecycle(t *testing.T) {
	s, m := setup(t, Policy{Workers: 1, Capacity: 2})
	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan int64, 1)
	run := func(ctx context.Context, r *Reporter) (json.RawMessage, error) {
		entered <- r.ID()
		<-ctx.Done()
		return json.RawMessage("42"), nil
	}
	id, err := m.Start(ctx, spec(), run)
	check(t, err)
	cancel()
	if got := <-entered; got != id {
		t.Fatal(got, id)
	}
	wait(t, m, id, "running")
	never := func(context.Context, *Reporter) (json.RawMessage, error) {
		t.Error("ran canceled work")
		return nil, nil
	}
	queued, err := m.Start(t.Context(), spec(), never)
	check(t, err)
	wait(t, m, queued, "queued")
	if _, err = m.Start(t.Context(), spec(), never); !errors.Is(err, ErrCapacity) {
		t.Fatal(err)
	}
	check(t, m.Cancel(queued))
	wait(t, m, queued, "canceled")
	check(t, m.Cancel(id))
	op := wait(t, m, id, "succeeded")
	if string(op.Result) != "42" {
		t.Fatal(op)
	}
	check(t, m.Shutdown(t.Context()))
	if _, err = m.Start(t.Context(), spec(), never); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	_, err = s.db.Exec("UPDATE operations SET status='running',finished=0 WHERE id=?", queued)
	check(t, err)
	reopened, err := Open(s.db, s.dir, Policy{})
	check(t, err)
	defer reopened.Close()
	history, err := reopened.List(t.Context(), 0, 10)
	check(t, err)
	if len(history) != 2 || history[0].Status != "interrupted" || history[1].Status != "succeeded" {
		t.Fatal(history)
	}
}

func TestJournal(t *testing.T) {
	s, m := setup(t, Policy{OperationBytes: 4096, MaxBytes: 1})
	ch, stop := m.Subscribe()
	defer stop()
	ready := make(chan struct{})
	release := make(chan struct{})
	id, err := m.Start(t.Context(), spec(), func(ctx context.Context, r *Reporter) (json.RawMessage, error) {
		for i := range 100 {
			if err := r.Report(Event{Level: "DEBUG", Message: "SECRET", Current: int64(i)}); err != nil {
				close(ready)
				return nil, err
			}
		}
		close(ready)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("SECRET")
	})
	check(t, err)
	<-ready
	if len(ch) != 1 {
		t.Fatal("notifications not coalesced")
	}
	c, err := s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if c.Bytes != 0 || !c.OverLimit {
		t.Fatal(c)
	}
	var events []Event
	var seq int64
	for {
		page, err := s.Logs(t.Context(), id, seq, 3)
		check(t, err)
		if len(page) == 0 {
			break
		}
		if len(page) > 3 {
			t.Fatal(page)
		}
		for _, e := range page {
			if e.Seq <= seq || strings.Contains(e.Message, "SECRET") {
				t.Fatal(e)
			}
			seq = e.Seq
			events = append(events, e)
		}
	}
	data, _ := json.Marshal(events)
	if !strings.Contains(string(data), "gap") || events[0].Current != 0 || events[len(events)-1].Current != 99 {
		t.Fatal(string(data))
	}
	close(release)
	op := wait(t, m, id, "failed")
	if strings.Contains(string(op.Diagnostic), "SECRET") {
		t.Fatal(op)
	}
	dir := filepath.Join(s.dir, "1")
	file := filepath.Join(dir, "output.log")
	out, err := os.ReadFile(file)
	check(t, err)
	if !strings.Contains(string(out), "DEBUG") || strings.Contains(string(out), "SECRET") {
		t.Fatal(string(out))
	}
	c, err = s.Cleanup(t.Context(), true, 0)
	check(t, err)
	if c.Bytes <= 0 || c.Bytes > 4096 {
		t.Fatal(c)
	}
	check(t, os.WriteFile(file, append(out, '{'), 0600))
	_, _ = s.Logs(t.Context(), id, 0, 100)
	op, err = s.Get(t.Context(), id)
	check(t, err)
	if op.LogIssue == "" {
		t.Fatal(op)
	}
	check(t, os.Rename(dir, dir+"original"))
	check(t, os.Symlink(dir+"original", dir))
	if _, err = s.Cleanup(t.Context(), false, 0); err == nil {
		t.Fatal("symlink accepted")
	}
	check(t, os.Remove(dir))
	check(t, os.Rename(dir+"original", dir))
	_, err = s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if _, err = os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	wait(t, m, id, "failed")
}

func TestShutdownAndHistory(t *testing.T) {
	s, m := setup(t, Policy{Workers: 1})
	entered := make(chan struct{})
	running, err := m.Start(t.Context(), spec(), func(ctx context.Context, r *Reporter) (json.RawMessage, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	check(t, err)
	<-entered
	for range 5 {
		_, err = m.Start(t.Context(), spec(), func(context.Context, *Reporter) (json.RawMessage, error) { t.Error("ghost write"); return nil, nil })
		check(t, err)
	}
	check(t, m.Shutdown(t.Context()))
	wait(t, m, running, "canceled")
	for range 2 {
		reopened, err := Open(s.db, s.dir, Policy{})
		check(t, err)
		list, err := reopened.List(t.Context(), 0, 10)
		check(t, err)
		if len(list) != 6 {
			t.Fatal(list)
		}
		for _, op := range list {
			if op.Status != "canceled" {
				t.Fatal(op)
			}
		}
		check(t, reopened.Close())
	}
}

func TestRetentionAndProjection(t *testing.T) {
	s, m := setup(t, Policy{})
	sp := spec()
	sp.ProjectResult = func(json.RawMessage) (json.RawMessage, error) { return nil, errors.New("SECRET") }
	sp.ProjectError = func(error) json.RawMessage { return json.RawMessage(`{"code":"safe"}`) }
	id, err := m.Start(t.Context(), sp, func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		if err := r.Report(Event{Level: "INFO", Message: "SECRET"}); err != nil {
			return nil, err
		}
		return json.RawMessage(`"SECRET"`), nil
	})
	check(t, err)
	op := wait(t, m, id, "failed")
	if string(op.Diagnostic) != `{"code":"safe"}` || len(op.Result) > 0 {
		t.Fatal(op)
	}
	_, err = s.db.Exec("UPDATE operations SET finished=?", time.Now().Add(-8*24*time.Hour).UnixNano())
	check(t, err)
	c, err := s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if c.Logs != 0 {
		t.Fatal(c)
	}
	c, err = s.Cleanup(t.Context(), false, 7*24*time.Hour)
	check(t, err)
	if c.Logs != 1 || c.History != 0 {
		t.Fatal(c)
	}
	_, err = s.db.Exec("UPDATE operations SET finished=?", time.Now().Add(-91*24*time.Hour).UnixNano())
	check(t, err)
	c, err = s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if c.History != 1 {
		t.Fatal(c)
	}
	if _, err = s.Get(t.Context(), id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestJournalSymlinkAndDamage(t *testing.T) {
	s, m := setup(t, Policy{})
	id, err := m.Start(t.Context(), spec(), func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		return json.RawMessage("1"), r.Report(Event{Level: "INFO", Message: "hello"})
	})
	check(t, err)
	wait(t, m, id, "succeeded")
	dir := filepath.Join(s.dir, "1")
	file := filepath.Join(dir, "events.jsonl")
	raw, err := os.ReadFile(file)
	check(t, err)
	raw[len(raw)-2] = '{'
	check(t, os.WriteFile(file, raw, 0600))
	events, err := s.Logs(t.Context(), id, 0, 10)
	check(t, err)
	if len(events) != 1 || events[0].Code != "gap" {
		t.Fatal(events)
	}
	if op := wait(t, m, id, "succeeded"); op.LogIssue == "" {
		t.Error("lost damage information")
	}
	check(t, os.Rename(file, file+".original"))
	check(t, os.Symlink("events.jsonl.original", file))
	if _, err = s.Cleanup(t.Context(), false, time.Nanosecond); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err = os.Stat(file + ".original"); err != nil {
		t.Fatal(err)
	}
}

func TestForeignJournal(t *testing.T) {
	s, m := setup(t, Policy{})
	dir := filepath.Join(s.dir, "1")
	check(t, os.Mkdir(dir, 0700))
	file := filepath.Join(dir, "events.jsonl")
	check(t, os.WriteFile(file, []byte("foreign"), 0600))
	id, err := m.Start(t.Context(), spec(), func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		for range 2 {
			if err := r.Report(Event{Level: "INFO", Message: "hello"}); err == nil {
				t.Error("accepted existing directory")
			}
		}
		return json.RawMessage("1"), nil
	})
	check(t, err)
	op := wait(t, m, id, "succeeded")
	if op.LogIssue == "" {
		t.Fatal(op)
	}
	_, err = s.Cleanup(t.Context(), false, time.Nanosecond)
	check(t, err)
	data, err := os.ReadFile(file)
	check(t, err)
	if string(data) != "foreign" {
		t.Fatal(string(data))
	}
}

func TestTerminalFailure(t *testing.T) {
	s, _ := setup(t, Policy{})
	m := NewManager(s)
	_, err := s.db.Exec(`CREATE TRIGGER blocked BEFORE UPDATE OF finished ON operations BEGIN SELECT RAISE(FAIL,'SECRET'); END;`)
	check(t, err)
	ch, stop := m.Subscribe()
	defer stop()
	calls := 0
	id, err := m.Start(t.Context(), spec(), func(context.Context, *Reporter) (json.RawMessage, error) { calls++; return json.RawMessage("42"), nil })
	check(t, err)
	timeout := time.After(time.Second)
	for {
		select {
		case <-ch:
			op, err := s.Get(t.Context(), id)
			check(t, err)
			if op.Status == "interrupted" {
				if !strings.Contains(string(op.Diagnostic), "operation.storage_error") || op.Finished.IsZero() {
					t.Fatal(op)
				}
				list, err := s.List(t.Context(), 0, 1)
				check(t, err)
				if len(list) != 1 || list[0].Status != op.Status || !list[0].Finished.Equal(op.Finished) {
					t.Fatal(list)
				}
				if !errors.Is(m.Shutdown(t.Context()), ErrStorage) || calls != 1 {
					t.Fatal("missing failure or replay")
				}
				return
			}
		case <-timeout:
			t.Fatal("followers blocked")
		}
	}
}

func TestReplacement(t *testing.T) {
	s, m := setup(t, Policy{})
	id, err := m.Start(t.Context(), spec(), func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		return json.RawMessage("42"), r.Report(Event{Level: "INFO", Message: "hello"})
	})
	check(t, err)
	wait(t, m, id, "succeeded")
	dir := filepath.Join(s.dir, "1")
	file := filepath.Join(dir, "events.jsonl")
	raw, err := os.ReadFile(file)
	check(t, err)
	check(t, os.Rename(file, file+".original"))
	check(t, os.WriteFile(file, []byte(strings.ReplaceAll(string(raw), "hello", "other")), 0600))
	events, err := s.Logs(t.Context(), id, 0, 10)
	check(t, err)
	if len(events) != 1 || events[0].Code != "gap" {
		t.Error("read replacement", events)
	}
	other, err := m.Start(t.Context(), spec(), func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		return json.RawMessage("42"), r.Report(Event{Level: "INFO", Message: "verified"})
	})
	check(t, err)
	wait(t, m, other, "succeeded")
	result, err := s.Cleanup(t.Context(), false, time.Nanosecond)
	if !errors.Is(err, errJournal) || result.Logs != 1 {
		t.Errorf("cleanup returned %+v, %v", result, err)
	}
	if _, err = os.Stat(filepath.Join(s.dir, "2", "events.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Error("verified journal retained")
	}
	if _, err = os.Stat(file); err != nil {
		t.Error(err)
	}
	check(t, os.Remove(file))
	check(t, os.Rename(file+".original", file))
	_, err = s.db.Exec("UPDATE operations SET finished=?", time.Now().Add(-91*24*time.Hour).UnixNano())
	check(t, err)
	_, err = s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if _, err = os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty expired directory retained")
	}
}

func TestLogCursor(t *testing.T) {
	s, m := setup(t, Policy{})
	id, err := m.Start(t.Context(), spec(), func(_ context.Context, r *Reporter) (json.RawMessage, error) {
		for range 4 {
			if err := r.Report(Event{Level: "INFO", Message: "hello"}); err != nil {
				return nil, err
			}
		}
		return json.RawMessage("42"), nil
	})
	check(t, err)
	wait(t, m, id, "succeeded")
	_, err = s.Logs(t.Context(), id, 0, 2)
	check(t, err)
	f, err := os.OpenFile(filepath.Join(s.dir, "1", "events.jsonl"), os.O_WRONLY, 0)
	check(t, err)
	_, err = f.WriteAt([]byte("X"), 0)
	check(t, err)
	check(t, f.Close())
	page, err := s.Logs(t.Context(), id, 2, 2)
	check(t, err)
	if len(page) != 2 || page[0].Seq != 3 {
		t.Fatal("reread consumed prefix", page)
	}
}

func TestTransientFailure(t *testing.T) {
	s, m := setup(t, Policy{})
	_, err := s.db.Exec(`CREATE TABLE attempts (id INTEGER);
 CREATE TRIGGER transient BEFORE UPDATE OF finished ON operations WHEN (SELECT count(*) FROM attempts)=0
 BEGIN INSERT INTO attempts VALUES(new.id); SELECT RAISE(IGNORE); END;`)
	check(t, err)
	calls := 0
	id, err := m.Start(t.Context(), spec(), func(context.Context, *Reporter) (json.RawMessage, error) { calls++; return json.RawMessage("42"), nil })
	check(t, err)
	op := wait(t, m, id, "succeeded")
	check(t, m.Shutdown(t.Context()))
	if calls != 1 || string(op.Result) != "42" {
		t.Fatal(calls, op)
	}
}

func TestCleanupRetryAfterCompletion(t *testing.T) {
	s, m := setup(t, Policy{MaxBytes: 1})
	ready := make(chan error, 1)
	id, err := m.Start(t.Context(), spec(), func(ctx context.Context, r *Reporter) (json.RawMessage, error) {
		ready <- r.Report(Event{Message: "running"})
		<-ctx.Done()
		return nil, ctx.Err()
	})
	check(t, err)
	check(t, <-ready)
	res, err := s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if !res.OverLimit {
		t.Fatal(res)
	}
	check(t, m.Cancel(id))
	select {
	case <-s.CleanupNeeded():
	case <-time.After(3 * time.Second):
		t.Fatal("no retry after completion")
	}
	res, err = s.Cleanup(t.Context(), false, 0)
	check(t, err)
	if res.OverLimit || res.Logs != 1 {
		t.Fatal(res)
	}
}

func TestOperationMigrations(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	check(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	// The initial schema matches pre-goose databases, without any version table.
	initial, err := migrations.ReadFile("migrations/sqlite/00001_initial.sql")
	check(t, err)
	_, err = db.Exec(string(initial))
	check(t, err)
	_, err = db.Exec(`INSERT INTO operations(id,kind,title,initiator,executor,request_id,status,created,finished,result)
		VALUES(1,'build','','','','','succeeded',1,2,?)`, []byte("42"))
	check(t, err)
	store, err := Open(db, filepath.Join(t.TempDir(), "operations"), Policy{})
	check(t, err)
	defer store.Close()
	got, err := store.Get(t.Context(), 1)
	check(t, err)
	if string(got.Result) != "42" {
		t.Fatal(got)
	}
	_, err = db.Exec("INSERT INTO goose_operationkit_version(version_id,is_applied) VALUES(9223372036854775807,1)")
	check(t, err)
	_, err = db.Exec("UPDATE operations SET status='running',finished=0 WHERE id=1")
	check(t, err)
	if future, err := Open(db, store.dir, Policy{}); err == nil {
		future.Close()
		t.Fatal("accepted future operation schema")
	}
	got, err = store.Get(t.Context(), 1)
	check(t, err)
	if got.Status != "running" {
		t.Fatal("changed operation in a future schema", got)
	}
}
