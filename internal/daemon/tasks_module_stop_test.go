package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Phases of a task tool call during TestGracefulStopKeepsAgentTaskCallsAnswered.
const (
	callServing  = iota // before the stop began
	callStopping        // the stop began, the tools sockets are still open
	callClosing         // the manager step, which closes the tools sockets, began
)

// toolCall is one task tool call of the agent and its outcome.
type toolCall struct {
	phase, endPhase int // when the call began and ended
	step            string
	code            int
	body            string
	err             error
}

// stopTraffic records the task tool calls an agent makes in a loop while
// the daemon stops.
type stopTraffic struct {
	sock     string
	started  atomic.Bool // the loop runs; set after sock
	phase    atomic.Int32
	step     atomic.Pointer[string] // the shutdown step that runs
	attempts atomic.Int64
	mu       sync.Mutex
	calls    []toolCall
}

// call makes one task tool call on a new connection and records it.
func (s *stopTraffic) call() {
	phase := int(s.phase.Load())
	c := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", s.sock)
		},
	}}
	rec := toolCall{phase: phase}
	if p := s.step.Load(); p != nil {
		rec.step = *p
	}
	resp, err := c.Post("http://unix/tools/tasks/mine", "application/json", strings.NewReader("{}"))
	if err != nil {
		rec.err = err
	} else {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		rec.code, rec.body = resp.StatusCode, string(raw)
	}
	rec.endPhase = int(s.phase.Load())
	s.mu.Lock()
	s.calls = append(s.calls, rec)
	s.mu.Unlock()
	s.attempts.Add(1)
}

// loop calls until done is closed.
func (s *stopTraffic) loop(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		default:
			s.call()
		}
	}
}

// waitCall waits until a call that began after waitCall was called has ended.
func (s *stopTraffic) waitCall() bool {
	n := s.attempts.Load()
	return testutil.WaitFor(20*time.Second, func() bool { return s.attempts.Load() >= n+2 })
}

// heldCall is a task tool call whose request body is sent only after the
// tools socket stopped accepting connections.
type heldCall struct {
	code int
	body string
	err  error
}

// holdCall opens a connection to sock and sends the head of a task tool call
// with "Expect: 100-continue" and its body missing. It returns once the
// server answered 100 Continue: the server has read the head and a handler
// reads the body, so the call is in flight (net/http drops a request whose
// head it reads only after Shutdown began). The returned channel gets the
// answer: the body is sent once sock refuses new connections, that is once
// the server's graceful shutdown has closed its listener and waits for this
// call.
func holdCall(sock string) (<-chan heldCall, error) {
	return holdUntil(sock, func() bool { return !socketAnswers(sock) })
}

func holdUntil(sock string, release func() bool) (<-chan heldCall, error) {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, err
	}
	// A failing run ends in an error instead of waiting for the go test timeout.
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	head := "POST /tools/tasks/mine HTTP/1.1\r\nHost: unix\r\nContent-Type: application/json\r\n" +
		"Content-Length: 2\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, head); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != http.StatusContinue {
		conn.Close()
		return nil, fmt.Errorf("want 100 Continue, got %v (%v)", resp, err)
	}
	out := make(chan heldCall, 1)
	go func() {
		defer conn.Close()
		closed := testutil.WaitFor(20*time.Second, release)
		if !closed {
			out <- heldCall{err: fmt.Errorf("the tools call was never released")}
			return
		}
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second)) // for the write and finalResponse
		if _, err := io.WriteString(conn, "{}"); err != nil {
			out <- heldCall{err: err}
			return
		}
		resp, err := finalResponse(br)
		if err != nil {
			out <- heldCall{err: err}
			return
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		out <- heldCall{code: resp.StatusCode, body: string(raw)}
	}()
	return out, nil
}

// finalResponse reads the responses on br up to the first that is not
// informational: the gateway relays the module's own 100 Continue too.
func finalResponse(br *bufio.Reader) (*http.Response, error) {
	for {
		resp, err := http.ReadResponse(br, nil)
		if err != nil || resp.StatusCode >= 200 {
			return resp, err
		}
	}
}

// TestGracefulStopKeepsAgentTaskCallsAnswered stops a daemon while an agent
// with the tasks capability calls its task tool in a loop. The shutdown hook
// makes the steps deterministic: before each step up to the manager's, which
// closes the tools sockets, it waits until a call made in that window has
// ended; at the manager's step it holds one call in flight, whose body is sent
// only after the tools socket stopped accepting connections. Every call made
// before the manager step gets the task answer, the held call too, and no call
// at all gets 503 module_unavailable: the tasks module stops after the tools
// sockets are closed. Calls after the socket closed fail to connect.
func TestGracefulStopKeepsAgentTaskCallsAnswered(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "tasks")

	traffic := &stopTraffic{}
	hookErrs := make(chan error, 32)
	var (
		mu    sync.Mutex // guards held and steps: the hook may still run when the stop timed out
		held  <-chan heldCall
		steps []string
	)
	loopDone := make(chan struct{})
	var stopLoop sync.Once
	endLoop := func() { stopLoop.Do(func() { close(loopDone) }) }
	t.Cleanup(endLoop)
	hook := func(name string) {
		mu.Lock()
		steps = append(steps, name)
		mu.Unlock()
		traffic.step.Store(&name)
		if !traffic.started.Load() {
			return // the daemon stops before the test set up its traffic
		}
		switch name {
		case "manager":
			if !traffic.waitCall() {
				hookErrs <- fmt.Errorf("no task tool call ended before step %s", name)
			}
			traffic.phase.Store(callClosing)
			h, err := holdCall(traffic.sock)
			if err != nil {
				hookErrs <- fmt.Errorf("hold a call: %w", err)
			}
			mu.Lock()
			held = h
			mu.Unlock()
		default:
			if traffic.phase.Load() == callClosing {
				endLoop() // the tools socket is closed
				return
			}
			if traffic.phase.Load() == callServing {
				traffic.phase.Store(callStopping)
			}
			if traffic.phase.Load() == callStopping && !traffic.waitCall() {
				hookErrs <- fmt.Errorf("no task tool call ended before step %s", name)
			}
		}
	}
	d := startModuleDaemon(t, base, "", Options{onShutdownStep: hook})
	d.createAgent(t, "tasker", "context,tasks")
	if _, err := d.cl.Call("POST", "/api/agents/tasker/start", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "ST", "name": "Stop"}); err != nil {
		t.Fatal(err)
	}
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "ST", "title": "held", "assignee": "tasker"})
	if err != nil {
		t.Fatal(err)
	}
	var task struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("create task = %s (%v)", raw, err)
	}
	want := `"key":"` + task.Key + `"`
	sock := toolsSocket(d.p, "tasker")
	waitAnswer(t, sock, "POST", "/tools/tasks/mine", 200, want)

	traffic.sock = sock
	traffic.started.Store(true)
	loopEnded := make(chan struct{})
	go func() {
		defer close(loopEnded)
		traffic.loop(loopDone)
	}()
	if !traffic.waitCall() {
		t.Fatal("no task tool call ended before the stop")
	}
	d.stop() // reports "daemon did not shut down" after 30 s
	endLoop()
	if t.Failed() {
		t.Fatal("the daemon did not stop; the steps and the held call are not read")
	}
	<-loopEnded
	close(hookErrs)
	for err := range hookErrs {
		t.Error(err)
	}
	traffic.mu.Lock()
	calls := slices.Clone(traffic.calls)
	traffic.mu.Unlock()
	mu.Lock()
	gotSteps, gotHeld := slices.Clone(steps), held
	mu.Unlock()
	checkStopTraffic(t, calls, want, gotSteps)
	if gotHeld == nil {
		t.Fatalf("no call was held at the manager step; steps %v", gotSteps)
	}
	h := <-gotHeld
	if h.err != nil || h.code != http.StatusOK || !strings.Contains(h.body, want) {
		t.Fatalf("held call = %d %s (%v), want 200 with %s", h.code, h.body, h.err, want)
	}
}

// checkStopTraffic checks the recorded calls: a call that ended before the
// manager step got the task answer; a later one got it or failed on its
// connection; none got 503 module_unavailable.
func checkStopTraffic(t *testing.T, calls []toolCall, want string, steps []string) {
	t.Helper()
	stopping := 0
	for i, c := range calls {
		if c.code == http.StatusServiceUnavailable || strings.Contains(c.body, "module_unavailable") {
			t.Errorf("call %d (phase %d) = %d %s during the stop", i, c.phase, c.code, c.body)
			continue
		}
		answered := c.err == nil && c.code == http.StatusOK && strings.Contains(c.body, want)
		switch {
		case c.endPhase == callClosing && c.err != nil:
			// In flight when the tools socket closed: net/http drops a
			// request whose head it reads after Shutdown began, and a
			// later dial is refused.
		case !answered:
			t.Errorf("call %d (phase %d, step %q) = %d %s (%v), want 200 with %s", i, c.phase, c.step, c.code, c.body, c.err, want)
		case c.phase == callStopping:
			stopping++
		}
	}
	// One call at least in each window from the first step to the manager's.
	if before := slices.Index(steps, "manager"); before <= 0 || stopping < before {
		t.Fatalf("%d calls answered while the stop ran steps %v, want one per step before manager", stopping, steps)
	}
}
