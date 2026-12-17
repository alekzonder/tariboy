// Package execution prepares an iteration and hands process ownership to its shim.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution/harness"
	"github.com/alekzonder/tariboy/next/core/internal/execution/userpath"
	"github.com/alekzonder/tariboy/next/core/shim"
)

type SkillDescriptor = harness.SkillDescriptor

type Spec struct {
	ShimBin, Socket, IterationDir, IterationID, Agent, CWD  string
	Harness, Prompt, Model, Effort, ProxyURL, CodexApproval string
	Interactive, Bare                                       bool
	Env                                                     []string
	Deadline                                                time.Time
	Skills                                                  []SkillDescriptor
	ImageName, ImageDigest, ImageSkillsDir                  string
}

func UserPath(ctx context.Context) string {
	path, err := userpath.Resolve(ctx, os.Getenv("SHELL"))
	if err != nil {
		return os.Getenv("PATH")
	}
	return path
}

func prepare(ctx context.Context, s Spec) ([]string, []string, error) {
	adapter, err := harness.Get(s.Harness, s.Env)
	if err != nil {
		return nil, nil, err
	}
	executable, err := harness.FindExecutable(adapter.Executable(), s.Env, s.CWD)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.Harness, err)
	}
	bridgeDir := filepath.Join(s.IterationDir, "bridge", s.Harness)
	bridge, err := adapter.SkillBridge(harness.SkillBridgeRequest{
		ImageName: s.ImageName, ImageDigest: s.ImageDigest, ImageSkillsDir: s.ImageSkillsDir,
		Skills: s.Skills, BridgeDir: bridgeDir,
	})
	if err != nil {
		return nil, nil, err
	}
	if len(bridge.Plan.Files) > 0 {
		if err := os.MkdirAll(bridgeDir, 0700); err != nil {
			return nil, nil, err
		}
		if err := os.Symlink(s.ImageSkillsDir, filepath.Join(bridgeDir, bridge.Plan.SkillDestination)); err != nil {
			return nil, nil, err
		}
		for _, f := range bridge.Plan.Files {
			path := filepath.Join(bridgeDir, f.Path)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return nil, nil, err
			}
			if err := os.WriteFile(path, f.Body, f.Mode); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := harness.ValidateSkillBridgeSupport(ctx, s.CWD, s.Env, executable, s.Harness, bridge.Support); err != nil {
		return nil, nil, err
	}
	prompt := filepath.Join(s.IterationDir, "PROMPT.md")
	if err := os.WriteFile(prompt, []byte(bridge.Launch.PromptPrefix+s.Prompt), 0600); err != nil {
		return nil, nil, err
	}
	argv, env, err := adapter.Command(s.CWD, prompt, harness.Config{
		SessionID: s.IterationID, Model: s.Model, Effort: s.Effort, Interactive: s.Interactive,
		Bare: s.Bare, ProxyURL: s.ProxyURL, CodexApproval: s.CodexApproval,
	})
	if err != nil {
		return nil, nil, err
	}
	if s.Harness == "stub" {
		argv[0] = executable
	}
	return append(argv, bridge.Launch.Args...), append(append(env, s.Env...), bridge.Launch.Env...), nil
}

// Launch checks cancellation through preparation. Once started, the shim and
// its watchdog must survive host shutdown. The host only reaps the process.
func Launch(ctx context.Context, s Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.IterationID == "" || s.ShimBin == "" || !filepath.IsAbs(s.Socket) || !filepath.IsAbs(s.IterationDir) || !filepath.IsAbs(s.CWD) {
		return errors.New("invalid iteration paths or identity")
	}
	if err := os.MkdirAll(filepath.Join(s.IterationDir, "logs"), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.IterationDir, "shim.lock"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return err
	}
	argv, env, err := prepare(ctx, s)
	if err != nil {
		return err
	}
	args := []string{"--iteration-dir", s.IterationDir, "--iteration-id", s.IterationID, "--agent", s.Agent, "--shim-sock", s.Socket, "--locked"}
	if !s.Deadline.IsZero() {
		args = append(args, "--hard-deadline", s.Deadline.UTC().Format(time.RFC3339Nano))
	}
	if s.Interactive {
		args = append(args, "--tmux-session", "tariboy-"+s.IterationID)
	}
	cmd := exec.Command(s.ShimBin, append(append(args, "--"), argv...)...)
	cmd.Env = env
	cmd.Dir = s.CWD
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{lock}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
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

func Status(s Spec) (shim.StatusResult, error) {
	st, err := client(s).Status()
	if err == nil && (st.IterationID == "" || st.IterationID != s.IterationID) {
		return shim.StatusResult{}, errors.New("iteration status identity mismatch")
	}
	return st, err
}
func Kill(s Spec) error                               { return client(s).Kill() }
func Attach(s Spec, cols, rows int) (net.Conn, error) { return client(s).Attach(cols, rows) }
func Resize(s Spec, cols, rows int) error             { return client(s).Resize(cols, rows) }
