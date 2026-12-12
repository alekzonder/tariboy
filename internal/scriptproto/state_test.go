package scriptproto

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// probeReleased probes path until its lock is free and returns that probe.
// flock belongs to the open file description: a parallel test of this
// package that forks (startScriptRun) gives its child a copy of every open
// descriptor until the child execs, so right after Close the lock can still
// look held for a moment. The daemon polls for the same reason.
func probeReleased(t *testing.T, path string) (*ScriptState, error) {
	t.Helper()
	var state *ScriptState
	var err error
	if !testutil.WaitFor(5*time.Second, func() bool {
		var alive bool
		alive, state, err = ProbeState(path)
		return err != nil || !alive
	}) {
		t.Fatalf("%s: lock still held 5s after the file was closed", filepath.Base(path))
	}
	return state, err
}

func TestProbeScriptStateLockedIsAlive(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "run.state")
	held, err := CreateState(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	alive, state, err := ProbeState(path)
	if err != nil || !alive || state != nil {
		t.Fatalf("alive=%v state=%v err=%v, want alive", alive, state, err)
	}
	if _, err := CreateState(path); err == nil {
		t.Fatal("a second state file was created over a live one")
	}
}

func TestProbeScriptStateFinishedReturnsResult(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "run.state")
	held, err := CreateState(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.WriteString(`{"exit_code":7}`); err != nil {
		t.Fatal(err)
	}
	held.Close()
	state, err := probeReleased(t, path)
	if err != nil || state == nil || state.ExitCode == nil || *state.ExitCode != 7 {
		t.Fatalf("state=%+v err=%v, want finished with 7", state, err)
	}
}

func TestProbeScriptStateMissingOrEmptyIsLost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.state")
	held, err := CreateState(empty)
	if err != nil {
		t.Fatal(err)
	}
	held.Close()
	garbage := filepath.Join(dir, "garbage.state")
	if err := os.WriteFile(garbage, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing.state"), empty, garbage} {
		state, err := probeReleased(t, path)
		if err != nil || state != nil {
			t.Fatalf("%s: state=%+v err=%v, want lost", filepath.Base(path), state, err)
		}
	}
}

func TestProbeScriptStateRejectsSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte(`{"exit_code":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "run.state")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if alive, state, err := ProbeState(link); err == nil || alive || state != nil {
		t.Fatalf("alive=%v state=%+v err=%v, want an error for a symlink", alive, state, err)
	}
	if _, err := CreateState(link); err == nil {
		t.Fatal("state file was created through a symlink")
	}
}

func TestOpenStateHeldPrefix(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "run.state")
	writer, err := CreateState(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	const prefix = "{\"pid\":13}\n"
	if _, err := writer.WriteString(prefix); err != nil {
		t.Fatal(err)
	}
	reader, held, err := OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil || !held || string(got) != prefix {
		t.Fatalf("held=%v prefix=%q err=%v", held, got, err)
	}
}

func TestProbeStateRejectsNonregular(t *testing.T) {
	t.Parallel()
	if alive, state, err := ProbeState(t.TempDir()); err == nil || alive || state != nil {
		t.Fatalf("alive=%v state=%+v err=%v, want an error for a directory", alive, state, err)
	}
}
