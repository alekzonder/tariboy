// Package execution prepares a thread and hands process ownership to its shim.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution/userpath"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type Spec struct {
	PrepareProxy                                           func(context.Context, string, string, bool, harnesskit.Config) (*harnesskit.Proxy, *os.File, error)
	Standalone                                             bool
	Idle                                                   time.Duration
	HarnessOptions                                         map[string]any
	ShimBin, Socket, IterationDir, IterationID, Agent, CWD string
	Harness, Prompt, Model, Effort, ProxyURL               string
	Mode, SessionID, SessionPolicy, PermissionMode         string
	ForkSessionID                                          string
	Env                                                    []string
	Deadline, StartedAt                                    time.Time
	Image                                                  harnesskit.SkillBridgeRequest
}

func UserPath(ctx context.Context) string {
	path, err := userpath.Resolve(ctx, os.Getenv("SHELL"))
	if err != nil {
		return os.Getenv("PATH")
	}
	return path
}

func (s Spec) Features() harnesskit.ModeFeatures {
	// A missing mode in old iteration records follows the process control protocol.
	if s.Mode == "" {
		return harnesskit.ModeFeatures{}
	}
	return harnesskit.DescribeMode(s.Mode)
}

func (s Spec) Target() shim.SessionTarget {
	return shim.SessionTarget{Owner: s.Agent, Run: s.IterationID, Socket: s.Socket}
}

func Launch(ctx context.Context, s Spec) error {
	if s.Mode == "" || s.Features().Session && s.SessionPolicy == "" && s.Idle <= 0 {
		return harnesskit.ErrInvalid
	}
	cfg := harnesskit.Config{Mode: s.Mode, Harness: s.Harness, SessionID: s.SessionID, ForkSessionID: s.ForkSessionID,
		CWD: s.CWD, Model: s.Model, Effort: s.Effort, PermissionMode: s.PermissionMode, HarnessOptions: s.HarnessOptions}
	if !s.Features().Session {
		cfg.SessionID = s.IterationID
	}
	return launch(ctx, SessionSpec{ShimBin: s.ShimBin, Env: s.Env, SessionConfig: shim.SessionConfig{
		SessionTarget: s.Target(), Dir: s.IterationDir, Deadline: s.Deadline, ProxyURL: s.ProxyURL,
		Config: cfg, Policy: s.SessionPolicy, Idle: s.Idle,
	}}, &s)
}

func Screen(s Spec) (string, error) { return client(s).Screen() }

func Send(ctx context.Context, s Spec, text string) error {
	if s.Features().Session {
		_, err := s.Target().Call(ctx, shim.SessionRequest{Method: "steer", Text: text})
		return err
	}
	return control(ctx, s).SendKeys(text)
}

func SendKeys(ctx context.Context, s Spec, items []harnesskit.KeyItem) error {
	if len(items) == 0 {
		return harnesskit.ErrInvalid
	}
	return control(ctx, s).SendKeysItems(items)
}

// Active covers startup before the RPC socket exists and shutdown through
// atomic result publication. After observing false, read Result again.
func Active(s Spec) (bool, error) {
	f, err := os.Open(filepath.Join(s.IterationDir, "shim.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 32))
	if err != nil || len(data) == 0 {
		return false, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return false, errors.New("invalid harness group")
	}
	// A dead shim cannot vouch for its group. Never send a real signal to a
	// recovered PID; even a reused group must block a second launch.
	if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		return false, nil
	}
	return liveGroup(pid)
}

func Result(s Spec) (shim.IterationResult, error) {
	var r struct {
		shim.IterationResult
		Code *int `json:"exit_code"`
	}
	data, err := os.ReadFile(filepath.Join(s.IterationDir, "result.json"))
	if err != nil {
		return shim.IterationResult{}, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return shim.IterationResult{}, err
	}
	if r.IterationID == "" || r.IterationID != s.IterationID {
		return shim.IterationResult{}, errors.New("iteration result identity mismatch")
	}
	if _, err := time.Parse(time.RFC3339Nano, r.EndedAt); err != nil || r.Code == nil {
		return shim.IterationResult{}, errors.New("incomplete iteration result")
	}
	r.ExitCode = *r.Code
	return r.IterationResult, nil
}

func client(s Spec) *shim.Client {
	c := shim.Dial(s.Socket)
	c.IterationID = s.IterationID
	return c
}

func control(ctx context.Context, s Spec) *shim.Client {
	c := client(s)
	c.Traceparent = shim.Traceparent(ctx)
	return c
}

func Status(ctx context.Context, s Spec) (shim.StatusResult, error) {
	if s.Features().Session {
		reply, err := s.Target().Call(ctx, shim.SessionRequest{Method: "status"})
		return shim.StatusResult{IterationID: s.IterationID, PID: reply.PID, Running: err == nil, StartedAt: s.StartedAt.Format(time.RFC3339Nano)}, err
	}
	st, err := client(s).Status()
	if err == nil && (st.IterationID == "" || st.IterationID != s.IterationID) {
		return shim.StatusResult{}, errors.New("iteration status identity mismatch")
	}
	return st, err
}

func Cancel(ctx context.Context, s Spec) error {
	if s.Features().Session {
		ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		_, err := s.Target().Call(ctx, shim.SessionRequest{Method: "cancel"})
		return err
	}
	return control(ctx, s).Kill()
}

func Attach(s Spec, cols, rows int) (net.Conn, error) { return client(s).Attach(cols, rows) }
func Resize(ctx context.Context, s Spec, cols, rows int) error {
	return control(ctx, s).Resize(cols, rows)
}
