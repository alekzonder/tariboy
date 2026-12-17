package tasksmodule

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

// Allow six-byte JSON escapes for each source byte plus the record envelope.
const maxWorkflowRecordBytes = 6*MaxSourceResultBytes + MaxResultBytes

// The persisted claim identifies the run even before the script has a PID.
type workflowIdentity struct {
	Kind      tasks.RunKind `json:"kind"`
	ID        int64         `json:"id"`
	TaskKey   string        `json:"task_key,omitempty"`
	Queue     string        `json:"queue,omitempty"`
	Source    string        `json:"source,omitempty"`
	StartedAt string        `json:"started_at"`
}

type workflowObservation struct {
	Held bool
	PID  int
	Done *workflowCompletion
}

// The recorder supplies the sanitized verdict. The observer derives the log path.
type workflowCompletion struct {
	Verdict
	ExitCode    *int
	FinishedAt  time.Time
	Interrupted bool
}

func (id workflowIdentity) runDir(base string) (string, error) {
	if base == "" || id.ID <= 0 {
		return "", errors.New("invalid workflow run path")
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	switch id.Kind {
	case tasks.RunKindSource:
		if id.TaskKey == "" && tasks.IsTaskDirKey(id.Queue) && tasks.IsTaskDirKey(id.Source) {
			return tasks.SourceRunDir(base, id.Queue, id.Source, id.ID), nil
		}
	case tasks.RunKindCheck, tasks.RunKindWatch:
		if id.Queue == "" && id.Source == "" && tasks.IsTaskDirKey(id.TaskKey) {
			return filepath.Join(base, "tasks", id.TaskKey, "runs", strconv.FormatInt(id.ID, 10)), nil
		}
	}
	return "", errors.New("invalid workflow run owner")
}

// Trust the selected base, including any symlink in its prefix. Check every
// directory below it before descending and narrow only the requested leaf.
func workflowDir(base, dir string, create bool) error {
	base, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return errors.New("invalid workflow directory")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	var path string
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		if create {
			if err := root.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("invalid workflow directory component")
		}
	}
	if create {
		return root.Chmod(rel, 0o700)
	}
	return nil
}

// One JSON line per append. The exact versioned header must match the database
// before even a complete PID line can be used.
func (id workflowIdentity) header() []byte {
	raw, _ := json.Marshal(struct {
		Version int `json:"version"`
		workflowIdentity
	}{1, id})
	return append(raw, '\n')
}

func (id workflowIdentity) create(base string) (*os.File, error) {
	dir, err := id.runDir(base)
	if err != nil {
		return nil, err
	}
	if id.StartedAt == "" {
		return nil, errors.New("missing workflow claim time")
	}
	stateDir := filepath.Join(dir, "../../state")
	for _, path := range []string{dir, stateDir} {
		if err := workflowDir(base, path, true); err != nil {
			return nil, err
		}
	}
	f, err := scriptproto.CreateState(scriptproto.StatePath(filepath.Join(dir, "run.log")))
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(id.header()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func recordWorkflowPID(f *os.File, pid int) error {
	if pid <= 0 {
		return errors.New("invalid workflow pid")
	}
	return json.NewEncoder(f).Encode(pid)
}

func recordWorkflowCompletion(f *os.File, kind tasks.RunKind, done workflowCompletion) error {
	if !done.valid(kind) {
		return errors.New("invalid workflow completion")
	}
	if err := json.NewEncoder(f).Encode(done); err != nil {
		return err
	}
	return f.Sync()
}

func (done workflowCompletion) valid(kind tasks.RunKind) bool {
	if done.FinishedAt.IsZero() || (done.Kind == tasks.VerdictOutcome) != (done.Outcome != "") {
		return false
	}
	if done.Items != nil && done.Kind != tasks.VerdictItems {
		return false
	}
	if done.Artifacts != nil && done.Kind != tasks.VerdictPass && done.Kind != tasks.VerdictOutcome {
		return false
	}
	if done.Interrupted {
		return done.Kind == ""
	}
	if done.Kind == tasks.VerdictFailure {
		return true
	}
	if done.ExitCode == nil {
		return false
	}
	switch done.Kind {
	case tasks.VerdictPass:
		return kind == tasks.RunKindCheck && *done.ExitCode == 0
	case tasks.VerdictReject:
		return kind == tasks.RunKindCheck && *done.ExitCode == scriptproto.RejectExit
	case tasks.VerdictQuiet:
		return (kind == tasks.RunKindWatch || kind == tasks.RunKindSource) && *done.ExitCode == scriptproto.QuietExit
	case tasks.VerdictOutcome:
		return kind == tasks.RunKindWatch && *done.ExitCode == 0
	case tasks.VerdictItems:
		return kind == tasks.RunKindSource && *done.ExitCode == 0 && checkSourceItems(done.Items, nil) == nil
	}
	return false
}

// A held lock always wins. Only operational errors call for another probe.
// A released file with no matching completion is a lost run.
func (id workflowIdentity) probe(base string) (workflowObservation, error) {
	var seen workflowObservation
	dir, err := id.runDir(base)
	if err != nil {
		return seen, err
	}
	if err := workflowDir(base, dir, false); errors.Is(err, os.ErrNotExist) {
		return seen, nil
	} else if err != nil {
		return seen, err
	}
	f, held, err := scriptproto.OpenState(scriptproto.StatePath(filepath.Join(dir, "run.log")))
	if f == nil {
		return seen, err
	}
	defer f.Close()
	seen.Held = held
	raw, err := io.ReadAll(io.LimitReader(f, maxWorkflowRecordBytes+1))
	if err != nil {
		return seen, err
	}
	body, ok := bytes.CutPrefix(raw, id.header())
	if !ok || id.StartedAt == "" || len(raw) > maxWorkflowRecordBytes {
		return seen, nil
	}
	if len(body) > 0 && body[0] != '{' {
		line, rest, found := bytes.Cut(body, []byte{'\n'})
		var pid int
		if !found || json.Unmarshal(line, &pid) != nil || pid <= 0 {
			return seen, nil
		}
		seen.PID = pid
		body = rest
	}
	if held || len(body) == 0 || body[len(body)-1] != '\n' {
		return seen, nil
	}
	var done workflowCompletion
	if json.Unmarshal(body, &done) == nil && done.valid(id.Kind) {
		// An exact line rejects duplicate fields, unknown fields and trailing bytes.
		canonical, _ := json.Marshal(done)
		if bytes.Equal(body[:len(body)-1], canonical) {
			seen.Done = &done
		}
	}
	return seen, nil
}

// A cancellation is a normal failure until the run transaction checks the
// task or queue. A service shutdown that stopped execution is an interruption.
type workflowStop string

const (
	workflowCancel   workflowStop = "cancel"
	workflowShutdown workflowStop = "stop"
)

func (s workflowStop) Error() string { return string(s) }

// Publish a complete marker exclusively. A failed or interrupted write can't
// leave an empty request blocking later attempts.
func (id workflowIdentity) requestStop(base string, reason workflowStop) error {
	if reason != workflowCancel && reason != workflowShutdown {
		return errors.New("invalid workflow stop reason")
	}
	dir, err := id.runDir(base)
	if err != nil {
		return err
	}
	if prior, err := readWorkflowStop(base, dir); err != nil || prior != "" {
		return err
	}
	f, err := os.CreateTemp(dir, ".stop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(string(reason))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	err = os.Link(f.Name(), filepath.Join(dir, "run.stop"))
	if errors.Is(err, os.ErrExist) {
		if prior, readErr := readWorkflowStop(base, dir); readErr == nil && prior != "" {
			return nil
		}
	}
	return err
}

func readWorkflowStop(base, dir string) (workflowStop, error) {
	if err := workflowDir(base, dir, false); err != nil {
		return "", err
	}
	f, _, err := scriptproto.OpenState(filepath.Join(dir, "run.stop"))
	if f == nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Mode() != 0o600 {
		return "", errors.New("invalid workflow stop marker permissions")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(len(workflowCancel)+1)))
	if err != nil {
		return "", err
	}
	reason := workflowStop(raw)
	if reason != workflowCancel && reason != workflowShutdown {
		return "", errors.New("invalid workflow stop marker")
	}
	return reason, nil
}
