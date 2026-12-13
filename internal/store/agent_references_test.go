package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestAgentReferenceMigration(t *testing.T) {
	t.Parallel()
	const migration = "0092_module_agent_references.sql"
	path := filepath.Join(t.TempDir(), "upgrade.db")
	s := openBeforeMigration(t, path, migration)
	before, err := s.SchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
		INSERT INTO agents(name,image_ref,enabled) VALUES ('bot','i:1',0);
		INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('OPS','Ops','t','t');
		INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at)
			VALUES (1,'OPS','workers','t','t'),(2,'OPS','review','t','t');
		INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'bot',0),(2,'bot',0)`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, path)
	defer s.Close()
	var through, members, refs, versions, broken int
	var integrity string
	if err := s.DB.QueryRow(`SELECT
		(SELECT count(*) FROM schema_migrations WHERE name <= ?),
		(SELECT count(*) FROM task_agent_pool_members m JOIN agents a ON a.name=m.agent WHERE a.enabled=0),
		(SELECT count(*) FROM module_agent_references),
		(SELECT count(*) FROM module_agent_reference_versions),
		(SELECT count(*) FROM pragma_foreign_key_check),
		(SELECT integrity_check FROM pragma_integrity_check)`, migration).
		Scan(&through, &members, &refs, &versions, &broken, &integrity); err != nil {
		t.Fatal(err)
	}
	if through != before+1 || members != 2 || refs != 0 || versions != 0 || broken != 0 || integrity != "ok" {
		t.Fatalf("migrations %d -> %d, members %d, references %d, versions %d, broken FKs %d, integrity %s",
			before, through, members, refs, versions, broken, integrity)
	}
	if _, err := s.DB.Exec(`DELETE FROM agents WHERE name='bot'`); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("embedded pool FK lost: %v", err)
	}
}

func newReferencedAgent(t *testing.T, s *Store, name string) modproto.AgentReference {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO agents(name,image_ref,enabled) VALUES (?, 'i:1', 0)`, name); err != nil {
		t.Fatal(err)
	}
	r := modproto.AgentReference{Name: name}
	if err := s.DB.QueryRow(`SELECT incarnation FROM agent_identities WHERE name=?`, name).Scan(&r.Incarnation); err != nil {
		t.Fatal(err)
	}
	return r
}

func referencePatch(version string, hold, release []modproto.AgentReference) modproto.AgentReferencePatch {
	if hold == nil {
		hold = []modproto.AgentReference{}
	}
	if release == nil {
		release = []modproto.AgentReference{}
	}
	return modproto.AgentReferencePatch{Version: version, Hold: hold, Release: release}
}

func applyReferences(t *testing.T, refs *AgentReferences, owner string, req modproto.AgentReferencePatch) string {
	t.Helper()
	next, err := refs.Patch(t.Context(), owner, req, nil)
	if err != nil || !modproto.ValidAgentIncarnation(next.Version) || next.Version == req.Version {
		t.Fatalf("patch %q at %q returned %+v, %v", owner, req.Version, next, err)
	}
	return next.Version
}

func readReferences(t *testing.T, refs *AgentReferences, owner string) modproto.AgentReferencePage {
	t.Helper()
	page, err := refs.Page(t.Context(), owner, 0, 500, "")
	if err != nil || page.References == nil {
		t.Fatalf("read %q at %q: %v (nil references: %v)", owner, page.Version, err, page.References == nil)
	}
	return page
}

func TestAgentReferenceVersion(t *testing.T) {
	t.Parallel()
	s := open(t)
	r := NewAgentReferences(s)
	bot := newReferencedAgent(t, s, "bot")
	pairs := []modproto.AgentReference{bot}
	for _, owner := range []string{"tasks", "other"} {
		page := readReferences(t, r, owner)
		if page.Version != "0" || page.Total != 0 || len(page.References) != 0 {
			t.Fatalf("initial page: %+v", page)
		}
		v := applyReferences(t, r, owner, referencePatch("0", pairs, nil))
		v = applyReferences(t, r, owner, referencePatch(v, pairs, nil))
		v = applyReferences(t, r, owner, referencePatch(v, nil, nil))
		page = readReferences(t, r, owner)
		if page.Version != v || page.Total != 1 || !reflect.DeepEqual(page.References, pairs) {
			t.Fatalf("after no-op: %+v", page)
		}
	}
	other := readReferences(t, r, "other")
	v := readReferences(t, r, "tasks").Version
	v = applyReferences(t, r, "tasks", referencePatch(v, nil, pairs))
	v = applyReferences(t, r, "tasks", referencePatch(v, nil, pairs))
	if page := readReferences(t, r, "tasks"); page.Version != v || page.Total != 0 {
		t.Fatalf("empty set lost version: %+v", page)
	}
	if _, err := s.DB.Exec(`DELETE FROM agents WHERE name='bot'`); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("other owner did not restrict deletion: %v", err)
	}
	if page := readReferences(t, r, "other"); !reflect.DeepEqual(page, other) {
		t.Fatalf("other owner changed: %+v", page)
	}
	applyReferences(t, r, "other", referencePatch(other.Version, nil, pairs))
	if _, err := s.DB.Exec(`DELETE FROM agents WHERE name='bot'`); err != nil {
		t.Fatal(err)
	}
	fresh := newReferencedAgent(t, s, "bot")
	if _, err := r.Patch(t.Context(), "tasks", referencePatch(v, pairs, nil), nil); !errors.Is(err, ErrAgentChanged) {
		t.Fatalf("hold captured before recreation: %v", err)
	}
	v = applyReferences(t, r, "tasks", referencePatch(v, []modproto.AgentReference{fresh}, nil))
	if _, err := r.Patch(t.Context(), "tasks", referencePatch(v, nil, pairs), nil); !errors.Is(err, ErrAgentChanged) {
		t.Fatalf("release captured before recreation: %v", err)
	}
}

func TestAgentReferenceConcurrentReplay(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "references.db")
	s := reopen(t, openBeforeMigration(t, path, "0092_module_agent_references.sql"), path)
	defer func() { s.Close() }()
	r := NewAgentReferences(s)
	a, b := newReferencedAgent(t, s, "a"), newReferencedAgent(t, s, "b")
	v := applyReferences(t, r, "owner", referencePatch("0", []modproto.AgentReference{b, a}, nil))
	start := make(chan struct{})
	type outcome struct {
		req    modproto.AgentReferencePatch
		result modproto.AgentReferenceResult
		err    error
	}
	done := make(chan outcome, 2)
	for _, pair := range []modproto.AgentReference{a, b} {
		go func() {
			req := referencePatch(v, nil, []modproto.AgentReference{pair})
			<-start
			result, err := r.Patch(t.Context(), "owner", req, nil)
			done <- outcome{req, result, err}
		}()
	}
	close(start)
	win, lose := <-done, <-done
	if win.err != nil {
		win, lose = lose, win
	}
	if win.err != nil || !errors.Is(lose.err, ErrReferenceConflict) || lose.result.Version != "" {
		t.Fatalf("patch results: %+v, %+v", win, lose)
	}
	remaining := lose.req.Release
	replay := func(want string) {
		t.Helper()
		if _, err := r.Patch(t.Context(), "owner", lose.req, nil); !errors.Is(err, ErrReferenceConflict) {
			t.Fatalf("late release: %v", err)
		}
		if page := readReferences(t, r, "owner"); page.Version != want || !reflect.DeepEqual(page.References, remaining) {
			t.Fatalf("late release changed set: %+v", page)
		}
	}
	s = reopen(t, s, path)
	r = NewAgentReferences(s)
	replay(win.result.Version)
	empty := applyReferences(t, r, "owner", referencePatch(win.result.Version, nil, remaining))
	s = reopen(t, s, path)
	r = NewAgentReferences(s)
	replay(applyReferences(t, r, "owner", referencePatch(empty, remaining, nil)))
}

func TestAgentReferenceRollback(t *testing.T) {
	t.Parallel()
	s := open(t)
	r := NewAgentReferences(s)
	a, b := newReferencedAgent(t, s, "a"), newReferencedAgent(t, s, "b")
	v := applyReferences(t, r, "owner", referencePatch("0", []modproto.AgentReference{a}, nil))
	before := readReferences(t, r, "owner")
	check := func(req modproto.AgentReferencePatch, admit func() error, want error) {
		t.Helper()
		result, err := r.Patch(t.Context(), "owner", req, admit)
		if err == nil || want != nil && !errors.Is(err, want) || result.Version != "" {
			t.Fatalf("patch = %+v, %v, want %v", result, err, want)
		}
		if after := readReferences(t, r, "owner"); !reflect.DeepEqual(before, after) {
			t.Fatalf("failed patch changed %+v to %+v", before, after)
		}
	}
	wrong := modproto.AgentReference{Name: "b", Incarnation: a.Incarnation}
	missing := modproto.AgentReference{Name: "absent", Incarnation: a.Incarnation}
	check(referencePatch(v, []modproto.AgentReference{b, missing}, nil), nil, ErrAgentChanged)
	check(referencePatch(v, nil, []modproto.AgentReference{a, wrong}), nil, ErrAgentChanged)
	check(referencePatch("0", []modproto.AgentReference{missing}, nil), nil, ErrReferenceConflict)
	denied := errors.New("denied")
	check(referencePatch(v, nil, []modproto.AgentReference{a}), func() error {
		if s.DB.Stats().InUse != 1 {
			t.Fatal("admission ran outside the writer")
		}
		return denied
	}, denied)
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_update BEFORE UPDATE ON module_agent_reference_versions
		BEGIN SELECT RAISE(ABORT,'injected error'); END`); err != nil {
		t.Fatal(err)
	}
	check(referencePatch(v, []modproto.AgentReference{b}, nil), nil, nil)
}

func TestAgentReferenceRemoval(t *testing.T) {
	t.Parallel()
	s := open(t)
	r := NewAgentReferences(s)
	a, b := newReferencedAgent(t, s, "a"), newReferencedAgent(t, s, "b")
	v := applyReferences(t, r, "owner", referencePatch("0", []modproto.AgentReference{a}, nil))
	finish, err := r.BeginRemoval(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if !r.Removing("a") || r.Removing("b") {
		t.Fatal("marker not scoped to a")
	}
	if _, err := r.Patch(t.Context(), "owner", referencePatch(v, []modproto.AgentReference{b, a}, nil), nil); !errors.Is(err, ErrAgentRemoving) {
		t.Fatalf("marked hold: %v", err)
	}
	v = applyReferences(t, r, "owner", referencePatch(v, nil, []modproto.AgentReference{a}))
	if got := readReferences(t, r, "owner"); got.Total != 0 {
		t.Fatalf("partial hold: %+v", got)
	}
	applyReferences(t, r, "owner", referencePatch(v, []modproto.AgentReference{b}, nil))
}

func TestAgentReferenceRemovalWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := NewAgentReferences(nil)
		first, err := r.BeginRemoval(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := r.BeginRemoval(ctx, "a"); done <- err }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("did not wait: %v", err)
		default:
		}
		second, err := r.BeginRemoval(t.Context(), "b")
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || !r.Removing("a") {
			t.Fatalf("canceled waiter: %v", err)
		}
		second()
		first()
		if r.Removing("a") || r.Removing("b") {
			t.Fatal("marker survived completion")
		}
	})
}

func TestAgentReferencePage(t *testing.T) {
	t.Parallel()
	s := open(t)
	r := NewAgentReferences(s)
	a, b := newReferencedAgent(t, s, "a-2"), newReferencedAgent(t, s, "a_1")
	v := applyReferences(t, r, "owner", referencePatch("0", []modproto.AgentReference{b, a}, nil))
	for i, pair := range []modproto.AgentReference{a, b} {
		page, err := r.Page(t.Context(), "owner", int64(i), 1, v)
		if err != nil || page.Version != v || page.Total != 2 || !reflect.DeepEqual(page.References, []modproto.AgentReference{pair}) {
			t.Fatalf("page %d: %+v, %v", i, page, err)
		}
		if _, err := r.Page(t.Context(), "owner", int64(i), 1, "0"); !errors.Is(err, ErrReferenceConflict) {
			t.Fatalf("stale page %d: %v", i, err)
		}
	}
}

func TestAgentReferenceCorruption(t *testing.T) {
	t.Parallel()
	for _, stmt := range []string{
		`UPDATE agent_identities SET incarnation=CAST(incarnation AS BLOB) WHERE name='b'`,
		`UPDATE agent_identities SET incarnation='broken' WHERE name='b'`,
		`DELETE FROM agent_identities WHERE name='b'`,
		`UPDATE module_agent_reference_versions SET version=CAST(version AS BLOB)`,
		`UPDATE module_agent_reference_versions SET version='0'`,
		`DELETE FROM module_agent_reference_versions`,
	} {
		t.Run(stmt, func(t *testing.T) {
			s := open(t)
			r := NewAgentReferences(s)
			a, b := newReferencedAgent(t, s, "a"), newReferencedAgent(t, s, "b")
			pairs := []modproto.AgentReference{a, b}
			v := applyReferences(t, r, "owner", referencePatch("0", pairs, nil))
			if _, err := s.DB.Exec(stmt); err != nil {
				t.Fatal(err)
			}
			if page, err := r.Page(t.Context(), "owner", 0, 500, ""); err == nil || page.References != nil {
				t.Errorf("returned %+v: %v", page, err)
			}
			if _, err := r.Patch(t.Context(), "owner", referencePatch(v, nil, pairs), nil); err == nil {
				t.Fatal("released despite inconsistent metadata")
			}
		})
	}
}

func TestAgentReferenceSize(t *testing.T) {
	t.Parallel()
	const maxBytes = 2 << 20
	s := open(t)
	r := NewAgentReferences(s)
	name := strings.Repeat("a", maxBytes-172)
	exact := newReferencedAgent(t, s, name)
	over := newReferencedAgent(t, s, name+"a")
	small := newReferencedAgent(t, s, "z")
	var body bytes.Buffer
	encode := func(value any) int {
		t.Helper()
		body.Reset()
		if err := json.NewEncoder(&body).Encode(value); err != nil {
			t.Fatal(err)
		}
		return body.Len()
	}
	for i, pair := range []modproto.AgentReference{exact, over} {
		pairs := []modproto.AgentReference{pair}
		full := strings.Repeat("b", 32)
		page := modproto.AgentReferencePage{Version: full, References: pairs, Total: math.MaxInt64}
		if n := encode(map[string]any{"ok": true, "result": page}); n != maxBytes+i {
			t.Fatalf("GET size %d, want %d", n, maxBytes+i)
		}
		if n := encode(referencePatch(full, nil, pairs)); n > maxBytes {
			t.Fatalf("release too large: %d", n)
		}
	}
	if _, err := r.Patch(t.Context(), "owner", referencePatch("0", []modproto.AgentReference{over}, nil), nil); !errors.Is(err, modproto.ErrAgentReferenceTooLarge) {
		t.Fatalf("unreadable first hold: %v", err)
	}
	v := applyReferences(t, r, "owner", referencePatch("0", []modproto.AgentReference{exact}, nil))
	v = applyReferences(t, r, "owner", referencePatch(v, []modproto.AgentReference{small}, nil))
	for i, pair := range []modproto.AgentReference{exact, small} {
		page, err := r.Page(t.Context(), "owner", int64(i), 500, v)
		if err != nil || page.Total != 2 || !reflect.DeepEqual(page.References, []modproto.AgentReference{pair}) || encode(map[string]any{"ok": true, "result": page}) > maxBytes {
			t.Fatalf("page %d: %d references, %v", i, len(page.References), err)
		}
	}
	applyReferences(t, r, "owner", referencePatch(v, nil, []modproto.AgentReference{exact}))
}

func TestAgentReferenceValidation(t *testing.T) {
	t.Parallel()
	pairs := make([]modproto.AgentReference, 501)
	for i := range pairs {
		pairs[i] = modproto.AgentReference{Name: strconv.Itoa(i), Incarnation: strings.Repeat("a", 32)}
	}
	if err := referencePatch("0", pairs[:500], nil).Validate(); err != nil {
		t.Fatal(err)
	}
	for i, req := range []modproto.AgentReferencePatch{
		{Version: "0", Hold: pairs[:1]},
		{Version: "0", Release: pairs[:1]},
		referencePatch("", nil, nil),
		referencePatch("0", pairs[:1], pairs[1:2]),
		referencePatch("0", nil, pairs),
		referencePatch("0", []modproto.AgentReference{pairs[0], pairs[0]}, nil),
		referencePatch("0", []modproto.AgentReference{{Name: "bad name", Incarnation: pairs[0].Incarnation}}, nil),
		referencePatch("0", []modproto.AgentReference{{Name: "bot", Incarnation: "invalid"}}, nil),
	} {
		if err := req.Validate(); !errors.Is(err, modproto.ErrInvalidAgentReference) {
			t.Errorf("invalid patch %d: %v", i, err)
		}
	}
}

// A writer can have passed the marker check before removal starts. Its
// uncommitted hold is invisible to the read pool.
func TestAgentReferenceFirstOwner(t *testing.T) {
	t.Parallel()
	s := open(t)
	r := NewAgentReferences(s)
	pair := newReferencedAgent(t, s, "bot")
	applyReferences(t, r, "zulu", referencePatch("0", []modproto.AgentReference{pair}, nil))
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if r.Removing(pair.Name) {
		t.Fatal("premature marker")
	}
	if err := changeReference(t.Context(), tx, "alpha", pair, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO module_agent_reference_versions VALUES ('alpha',lower(hex(randomblob(16))))`); err != nil {
		t.Fatal(err)
	}
	finish, err := r.BeginRemoval(t.Context(), pair.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if page := readReferences(t, r, "alpha"); page.Total != 0 {
		t.Fatal("read pool saw uncommitted hold")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	before := s.DB.Stats().WaitCount
	go func() {
		_, err := r.FirstOwner(ctx, pair.Name)
		done <- err
	}()
	if !testutil.WaitFor(5*time.Second, func() bool { return s.DB.Stats().WaitCount > before }) {
		t.Fatal("owner read did not wait for writer")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if owner, err := r.FirstOwner(t.Context(), pair.Name); err != nil || owner != "alpha" {
		t.Fatalf("first owner = %q,%v", owner, err)
	}
	if owner, err := r.FirstOwner(t.Context(), "other"); err != nil || owner != "" {
		t.Fatalf("unreferenced owner = %q,%v", owner, err)
	}
}
