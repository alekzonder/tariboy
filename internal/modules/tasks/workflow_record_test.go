package tasksmodule

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const recordStart = "2026-12-12T10:00:00.123456789Z"

func releasedWorkflowRecord(t *testing.T, base string, id workflowIdentity) workflowObservation {
	t.Helper()
	var got workflowObservation
	var err error
	// A parallel fork can briefly inherit a copy before exec.
	if !testutil.WaitFor(5*time.Second, func() bool {
		got, err = id.probe(base)
		return err != nil || !got.Held
	}) || err != nil {
		t.Fatalf("probe after release: %+v, %v", got, err)
	}
	return got
}

func TestWorkflowRecordRoundTrip(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	large := strings.Repeat("<", 5000)
	now := time.Now().UTC()
	for _, tc := range []struct {
		id   workflowIdentity
		dir  string
		done workflowCompletion
	}{
		{workflowIdentity{Kind: tasks.RunKindCheck, TaskKey: "A-1", ID: 1, StartedAt: recordStart}, "tasks/A-1/runs/1",
			workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictPass, Artifacts: map[string]string{"report": large}}, ExitCode: new(0), FinishedAt: now}},
		{workflowIdentity{Kind: tasks.RunKindWatch, TaskKey: "A-1", ID: 2, StartedAt: recordStart}, "tasks/A-1/runs/2",
			workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictOutcome, Outcome: "done"}, ExitCode: new(0), FinishedAt: now}},
		{workflowIdentity{Kind: tasks.RunKindSource, Queue: "A", Source: "in", ID: 1, StartedAt: recordStart}, "task-queues/A/sources/in/runs/1",
			workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictItems, Items: []tasks.SourceItem{{Key: "k", Title: strings.Repeat("[redacted]a", 120), Description: large}}}, ExitCode: new(0), FinishedAt: now}},
	} {
		f, err := tc.id.create(base)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		dir := filepath.Join(base, tc.dir)
		if f.Name() != scriptproto.StatePath(filepath.Join(dir, "run.log")) {
			t.Fatal(f.Name())
		}
		for path, mode := range map[string]os.FileMode{dir: 0o700, f.Name(): 0o600, filepath.Join(dir, "../../state"): 0o700} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != mode {
				t.Fatalf("mode of %s: %v %v", path, info, err)
			}
		}
		if _, err := tc.id.create(base); err == nil {
			t.Fatal("duplicate creation")
		}
		if got, err := tc.id.probe(base); err != nil || got != (workflowObservation{Held: true}) {
			t.Fatalf("before launch: %+v %v", got, err)
		}
		if err := recordWorkflowPID(f, 123); err != nil {
			t.Fatal(err)
		}
		if got, err := tc.id.probe(base); err != nil || got != (workflowObservation{Held: true, PID: 123}) {
			t.Fatalf("after launch: %+v %v", got, err)
		}
		if err := recordWorkflowCompletion(f, tc.id.Kind, tc.done); err != nil {
			t.Fatal(err)
		}
		if got, err := tc.id.probe(base); err != nil || got != (workflowObservation{Held: true, PID: 123}) {
			t.Fatalf("before release: %+v %v", got, err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		got := releasedWorkflowRecord(t, base, tc.id)
		if got.PID != 123 || !reflect.DeepEqual(got.Done, &tc.done) {
			t.Fatalf("round trip failed for %s", tc.id.Kind)
		}
	}
}

func TestWorkflowRecordUntrusted(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	id := workflowIdentity{Kind: tasks.RunKindCheck, TaskKey: "A-1", ID: 1, StartedAt: recordStart}
	if got := releasedWorkflowRecord(t, base, id); got != (workflowObservation{}) {
		t.Fatalf("missing: %+v", got)
	}
	f, err := id.create(base)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := recordWorkflowPID(f, 123); err != nil {
		t.Fatal(err)
	}
	done := workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictPass}, ExitCode: new(0), FinishedAt: time.Now().UTC()}
	if err := recordWorkflowCompletion(f, id.Kind, done); err != nil {
		t.Fatal(err)
	}
	f.Close()
	raw, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	change := func(old, next string) []byte {
		if !bytes.Contains(raw, []byte(old)) {
			t.Fatal(old)
		}
		return bytes.Replace(raw, []byte(old), []byte(next), 1)
	}
	for name, data := range map[string][]byte{
		"empty": nil, "partial start": raw[:6], "version": change(`"version":1`, `"version":2`),
		"owner": change("A-1", "A-2"), "id": change(`"id":1`, `"id":2`),
		"claim": change("123456789Z", "123456788Z"), "kind": change("check", "watch"),
		"malformed pid": change("\n123\n", "\n+123\n"),
		"negative pid":  change("\n123\n", "\n-1\n"), "zero pid": change("\n123\n", "\n0\n"),
	} {
		if err := os.WriteFile(f.Name(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := releasedWorkflowRecord(t, base, id); got != (workflowObservation{}) {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	for name, data := range map[string][]byte{
		"torn": raw[:len(raw)-2], "no newline": raw[:len(raw)-1],
		"trailing": append(bytes.Clone(raw), "{}\n"...),
		"oversize": append(bytes.Clone(raw), bytes.Repeat([]byte(" "), maxWorkflowRecordBytes)...),
		"verdict":  change("pass", "items"), "wrong exit": change(`"ExitCode":0`, `"ExitCode":112`),
		"injected path":  change(`"Kind":"pass"`, `"Kind":"pass","LogPath":"/outside"`),
		"wrong payload":  change(`"Outcome":""`, `"Outcome":"done"`),
		"missing finish": change(done.FinishedAt.Format(time.RFC3339Nano), "0001-01-01T00:00:00Z"),
	} {
		if err := os.WriteFile(f.Name(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := releasedWorkflowRecord(t, base, id); got.Done != nil {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

func TestWorkflowRecordWithoutPID(t *testing.T) {
	t.Parallel()
	for _, done := range []workflowCompletion{
		{Interrupted: true, FinishedAt: time.Now().UTC()},
		{Verdict: failure("could not start"), FinishedAt: time.Now().UTC()},
	} {
		base := t.TempDir()
		id := workflowIdentity{Kind: tasks.RunKindCheck, TaskKey: "A-1", ID: 1, StartedAt: recordStart}
		f, err := id.create(base)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := recordWorkflowCompletion(f, id.Kind, done); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if got := releasedWorkflowRecord(t, base, id); got.PID != 0 || !reflect.DeepEqual(got.Done, &done) {
			t.Fatalf("without PID: %+v", got)
		}
	}
}

func TestWorkflowRecordUnsafePaths(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	for _, id := range []workflowIdentity{
		{Kind: tasks.RunKindCheck, TaskKey: "../escape"},
		{Kind: tasks.RunKindSource, Queue: "..", Source: "in"},
		{Kind: tasks.RunKindSource, Queue: "A", Source: "a/b"},
	} {
		id.ID, id.StartedAt = 1, recordStart
		if _, err := id.create(base); err == nil {
			t.Fatalf("created for %+v", id)
		}
		if _, err := id.probe(base); err == nil {
			t.Fatalf("read for %+v", id)
		}
	}
	id := workflowIdentity{Kind: tasks.RunKindCheck, TaskKey: "A-1", ID: 1, StartedAt: recordStart}
	for _, link := range []string{"tasks", "tasks/A-1", "tasks/A-1/state", "tasks/A-1/runs/1", "tasks/A-1/runs/1/run.state"} {
		base, outside := t.TempDir(), t.TempDir()
		if err := os.Chmod(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(base, link)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Fatal(err)
		}
		if _, err := id.create(base); err == nil {
			t.Fatalf("created through %s", link)
		}
		if !strings.HasSuffix(link, "/state") {
			if _, err := id.probe(base); err == nil {
				t.Fatalf("read through %s", link)
			}
		}
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Fatalf("write through %s: %v %v", link, entries, err)
		}
		if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("chmod through %s: %v %v", link, info, err)
		}
	}
	target := t.TempDir()
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	f, err := id.create(alias)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("base: %v %v", info, err)
	}
	if err := os.Remove(f.Name()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.Name(), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := id.probe(alias); err == nil {
		t.Fatal("read a directory")
	}
}

func TestWorkflowRecordSourceItems(t *testing.T) {
	t.Parallel()
	id := workflowIdentity{Kind: tasks.RunKindSource, Queue: "A", Source: "in", ID: 1, StartedAt: recordStart}
	many := make([]tasks.SourceItem, MaxSourceItems+1)
	for i := range many {
		many[i] = tasks.SourceItem{Key: strconv.Itoa(i), Title: "task"}
	}
	for name, items := range map[string][]tasks.SourceItem{
		"too many":    many,
		"duplicate":   {many[0], many[0]},
		"missing key": {many[0], {Title: "task"}},
		"bad key":     {{Key: "a b", Title: "task"}},
		"long key":    {{Key: strings.Repeat("x", MaxSourceKeyBytes+1), Title: "task"}},
	} {
		base := t.TempDir()
		f, err := id.create(base)
		if err != nil {
			t.Fatal(err)
		}
		done := workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictItems, Items: items}, ExitCode: new(0), FinishedAt: time.Now().UTC()}
		// Encode directly to exercise the reader independently of writer validation.
		err = json.NewEncoder(f).Encode(done)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := releasedWorkflowRecord(t, base, id); got.Done != nil {
			t.Errorf("accepted %s", name)
		}
	}
}
