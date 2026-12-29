package harnesskit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

type object = map[string]any

const maxFrame = 16 << 20
const timeout = 30 * time.Second

type frame struct {
	ID             json.RawMessage
	Method         string
	Params, Result object
	Error          *rpcError
}

func decodeLine(line []byte, dst any) bool {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber() // Keep tool arguments exact in approvals, events and history.
	return decoder.Decode(dst) == nil && len(bytes.TrimSpace(line[decoder.InputOffset():])) == 0
}

func (s *Session) start(c Config) error {
	args := commands[c.Harness]
	if c.Harness == "codex" {
		args = c.codexExclusions(args)
	}
	if c.Harness == "claude" {
		args = s.claudeArgs(c, args)
	}
	bin, err := c.executable(args[0])
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, append(args[1:], c.Skills.Args...)...)
	cmd.Dir = c.CWD
	if c.StartupLease != nil {
		cmd.ExtraFiles = []*os.File{c.StartupLease}
	}
	cmd.Env = append(c.environment(), c.Skills.Env...)
	if c.Harness == "opencode" {
		c.MCP = nil
		cmd.Env, err = c.openCodeEnv(cmd.Env)
		if err != nil {
			return err
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return ErrClosed
	}
	s.stdin = in
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return ErrClosed
	}
	if cmd.Start() != nil {
		in.Close()
		out.Close()
		return ErrClosed
	}
	s.stdout = out
	s.pid = cmd.Process.Pid
	if c.Started != nil {
		if err := c.Started(s.pid); err != nil {
			s.stop()
			cmd.Wait()
			return err
		}
	}
	go func() {
		scan := bufio.NewScanner(out)
		scan.Buffer(nil, maxFrame)
		for scan.Scan() {
			if s.claude != nil {
				if !s.claudeFrame(scan.Bytes()) {
					break
				}
				continue
			}
			var f frame
			if !decodeLine(scan.Bytes(), &f) || !s.dispatch(f) {
				break
			}
		}
		s.stop()
		cmd.Wait()
		s.mu.Lock()
		if s.turn != "" {
			s.finish("error", "disconnected")
		}
		if s.claude != nil {
			close(s.claude.init)
		}
		if s.lifecycleEvents && s.seq != 0 {
			s.publish(Event{Kind: "exited", SessionID: s.id})
		}
		close(s.events)
		s.mu.Unlock()
		close(s.done)
	}()
	return nil
}

func (s *Session) stop() {
	s.once.Do(func() {
		close(s.closed)
		syscall.Kill(-s.pid, syscall.SIGKILL)
		s.stdin.Close()
		s.stdout.Close()
	})
}

// All writes and frame dispatch hold mu. A stuck child cannot hold it indefinitely.
func (s *Session) write(m object) error {
	if s.claude == nil {
		m["jsonrpc"] = "2.0"
	}
	b, err := json.Marshal(m)
	if err != nil || len(b) >= maxFrame {
		return ErrInvalid
	}
	timer := time.AfterFunc(timeout, s.stop)
	defer timer.Stop()
	if _, err = s.stdin.Write(append(b, '\n')); err != nil {
		s.stop()
		return ErrClosed
	}
	return nil
}

func (s *Session) request(method string, p object, cb func(frame)) error {
	s.serial++
	id := strconv.Itoa(s.serial)
	s.pending[id] = cb
	err := s.write(object{"id": s.serial, "method": method, "params": p})
	if err != nil {
		delete(s.pending, id)
	}
	return err
}

func (s *Session) call(ctx context.Context, method string, p object) (object, error) {
	return s.callInput(ctx, Event{}, method, p)
}

func (s *Session) callInput(ctx context.Context, prompt Event, method string, p object) (object, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reply := make(chan frame, 1)
	s.mu.Lock()
	previousEcho := s.suppressACPEcho
	var ackErr error
	err := s.request(method, p, func(f frame) {
		// Bind before the next notification can arrive on the reader goroutine.
		if s.id == "" && f.Result != nil {
			switch method {
			case "thread/start", "thread/fork":
				s.id = str(child(f.Result, "thread"), "id")
			case "session/new":
				s.id = str(f.Result, "sessionId")
			}
		}
		if method == "_session/steering" && str(f.Result, "outcome") != "injected" {
			s.suppressACPEcho = previousEcho
		} else if method == "turn/steer" && f.Result != nil && str(f.Result, "turnId") != prompt.RequestID {
			ackErr = ErrClosed
		} else if f.Result != nil {
			s.acceptInput(prompt, method, f.Result)
		}
		reply <- f
	})
	if err == nil && method == "_session/steering" {
		s.suppressACPEcho = s.iteration || prompt.ClientRequestID != ""
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-ctx.Done():
		switch method {
		case "thread/turns/list", "thread/items/list", "thread/read", "session/list":
			// Timing out a read-only request must not interrupt a concurrent turn.
		default:
			s.stop()
		}
		return nil, ctx.Err()
	case <-s.closed:
		return nil, ErrClosed
	case f := <-reply:
		if f.Error != nil {
			if f.Error.unsupported(method) {
				return nil, ErrUnsupported
			}
			if f.Error.sessionLost(method, s.id) {
				return nil, ErrSessionLost
			}
			return nil, ErrRejected
		}
		return f.Result, ackErr
	}
}

func (e *rpcError) unsupported(method string) bool {
	switch method {
	case codexSetSkillRoots:
		// Codex can reject an unknown request while decoding its method enum.
		return e.Code == -32601 || e.Code == -32600
	case "thread/turns/list", "thread/items/list", "turn/steer", "_session/steering", "thread/fork":
		return e.Code == -32601
	}
	return false
}

// Dispatch holds mu. Publish before the next frame, keeping the captured turn
// even if completion raced a steering acknowledgment.
func (s *Session) acceptInput(prompt Event, method string, result object) {
	if method == "turn/start" {
		turn := child(result, "turn")
		s.turn = str(turn, "id")
		s.turnID = s.turn
		s.accepted = s.turn != ""
		prompt.RequestID, prompt.ItemID = s.turn, codexPromptItem(turn)
	}
	steered := method == "turn/steer" || method == "_session/steering"
	if prompt.RequestID != "" && (prompt.ClientRequestID != "" || s.iteration && steered) {
		s.publish(prompt)
	}
}

func (s *Session) dispatch(f frame) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Method == "" {
		cb := s.pending[string(f.ID)]
		if cb == nil || (f.Result == nil) == (f.Error == nil) {
			return false
		}
		delete(s.pending, string(f.ID))
		cb(f)
		return true
	}
	if len(f.ID) > 0 {
		if s.turn != "" && !s.cancelling && s.permission(f) {
			return true
		}
		return s.write(object{"id": f.ID, "error": object{"code": -32601, "message": "unsupported request"}}) == nil
	}
	if s.codex {
		s.codexUpdate(f)
	} else if f.Method == "session/update" && s.id != "" && str(f.Params, "sessionId") == s.id {
		s.acpUpdate(child(f.Params, "update"))
	}
	return true
}
func str(o object, key string) string   { v, _ := o[key].(string); return v }
func child(o object, key string) object { v, _ := o[key].(object); return v }
func list(o object, key string) []object {
	a, _ := o[key].([]any)
	var out []object
	for _, item := range a {
		if m, ok := item.(object); ok {
			out = append(out, m)
		}
	}
	return out
}

type rpcError struct {
	Code    int
	Message string
	Data    json.RawMessage
}

func (e *rpcError) sessionLost(method, id string) bool {
	if id == "" {
		return false
	}
	switch method {
	case "thread/resume":
		return e.Code == -32600 && e.Message == "no rollout found for thread id "+id
	case "session/load", "session/resume":
		var data struct{ SessionID string }
		if json.Unmarshal(e.Data, &data) != nil || data.SessionID != id {
			return false
		}
		return e.Code == -32002 && e.Message == "Resource not found" || e.Code == -32602 && e.Message == "Invalid params: session not found: "+id
	}
	return false
}

func (c Config) executable(name string) (string, error) {
	if c.Env == nil {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
		return "", ErrUnsupported
	}
	var path string
	for _, kv := range c.Env {
		if len(kv) >= 5 && kv[:5] == "PATH=" {
			path = kv[5:]
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path, nil
		}
	}
	return "", ErrUnsupported
}
