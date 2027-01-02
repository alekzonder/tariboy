package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

type SessionTarget struct{ Owner, Run, Socket string }
type SessionConfig struct {
	Telemetry *Telemetry `json:",omitempty"`
	SessionTarget
	Config        harnesskit.Config
	Dir, ProxyURL string
	ProxyRoutes   map[string]harnesskit.Route `json:",omitempty"`
	Prompt        string
	Policy        string
	Idle          time.Duration
	Deadline      time.Time
}
type SessionRequest struct {
	Traceparent                                  string `json:",omitempty"`
	Cursor                                       string `json:",omitempty"`
	TitleBytes                                   int    `json:",omitempty"` // First prompt without the attachment suffix.
	RequestID                                    string `json:",omitempty"`
	ClientRequestID                              string `json:",omitempty"`
	Owner, Run, Method, Text, Permission, Choice string
	After                                        uint64
}
type SessionReply struct {
	Telemetry                           json.RawMessage `json:",omitempty"`
	Next                                string          `json:",omitempty"`
	Paged                               bool            `json:",omitempty"`
	ClientRequestID                     string          `json:",omitempty"`
	NativeTitle                         *string         `json:",omitempty"`
	Owner, Run, SessionID, State, Error string
	PID                                 int
	Resume, History, Steering           harnesskit.Support
	harnesskit.Snapshot
	Gap    bool
	Events []harnesskit.Event
}

// Older harnesskit versions and process harnesses can omit title metadata.
func (r *SessionReply) readTitle(h harnesskit.Harness) {
	if source, ok := h.(interface{ SessionTitle() *string }); ok {
		r.NativeTitle = source.SessionTitle()
	}
}

var sessionErrors = []error{harnesskit.ErrHistoryEventTooLarge, harnesskit.ErrSessionLost, harnesskit.ErrInvalid, harnesskit.ErrBusy, harnesskit.ErrUnsupported, harnesskit.ErrRejected}

func (r SessionReply) Err() error {
	if r.Error == "" {
		return nil
	}
	for _, e := range sessionErrors {
		if r.Error == e.Error() {
			return e
		}
	}
	return harnesskit.ErrClosed
}
func (r *SessionReply) fail(err error) {
	if err != nil {
		r.Error = harnesskit.ErrClosed.Error()
		for _, e := range sessionErrors {
			if errors.Is(err, e) {
				r.Error = e.Error()
				break
			}
		}
	}
}

const sessionFrame = 16 << 20

func (t SessionTarget) Call(ctx context.Context, q SessionRequest) (SessionReply, error) {
	var r SessionReply
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", t.Socket)
	if err != nil {
		return r, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	q.Owner, q.Run = t.Owner, t.Run
	q.Traceparent = ""
	if sessionActions[q.Method] != "" {
		q.Traceparent = Traceparent(ctx)
	}
	data, err := q.marshal(sessionFrame)
	if err != nil || len(data) >= sessionFrame {
		return r, harnesskit.ErrInvalid
	}
	if _, err = c.Write(append(data, '\n')); err != nil {
		return r, harnesskit.ErrClosed
	}
	limit := int64(sessionFrame)
	if q.Method == telemetryMethod {
		limit = 65 << 10
	}
	if json.NewDecoder(io.LimitReader(c, limit)).Decode(&r) != nil || r.Owner != t.Owner || r.Run != t.Run {
		return SessionReply{}, harnesskit.ErrClosed
	}
	// A shim from before send-idle rejects unknown commands as invalid.
	if q.Method == "send-idle" && r.Err() == harnesskit.ErrInvalid {
		return r, harnesskit.ErrUnsupported
	}
	return r, r.Err()
}

func (t SessionTarget) HistoryPage(ctx context.Context, cursor string) (harnesskit.HistoryPage, error) {
	r, err := t.Call(ctx, SessionRequest{Method: "history-page", Cursor: cursor})
	// Pre-pagination shims reject unknown methods differently for agents and threads.
	if !r.Paged && (err == harnesskit.ErrInvalid || err == harnesskit.ErrUnsupported) {
		r, err = t.Call(ctx, SessionRequest{Method: "history"})
		if err == nil {
			return harnesskit.PageHistory(r.Events, cursor)
		}
	}
	return harnesskit.HistoryPage{Events: r.Events, Next: r.Next}, err
}

func sessionMain() error {
	syscall.CloseOnExec(3)
	lock := os.NewFile(3, "shim.lock")
	defer lock.Close()
	var s SessionConfig
	if json.NewDecoder(os.Stdin).Decode(&s) != nil || s.Owner == "" || s.Run == "" {
		return harnesskit.ErrInvalid
	}
	defer harnesskit.CleanupNativeFiles(s.Dir)
	s.Config.Env = os.Environ()
	s.Config.StartupLease = lock
	if s.ProxyURL != "" {
		s.Config.Proxy = &harnesskit.Proxy{BaseURL: s.ProxyURL, Routes: s.ProxyRoutes}
		if s.ProxyRoutes != nil {
			syscall.CloseOnExec(4)
			listener := os.NewFile(4, "proxy")
			defer listener.Close()
			release, err := holdProxy(listener, s.Socket, s.ProxyURL)
			if err != nil {
				return err
			}
			defer release()
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if !harnesskit.DescribeMode(s.Config.Mode).Session {
		// Follow the directory inherited at fork even if it was renamed during startup.
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		s.Config.CWD = cwd
		return runProcess(ctx, s)
	}
	s.Config.Started = func(pid int) error { _, err := fmt.Fprintln(lock, pid); return err }
	if !s.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, s.Deadline)
		defer cancel()
	}
	return runSession(ctx, s)
}

func runSession(ctx context.Context, c SessionConfig) error {
	if c.Policy != "" {
		return runIterationSession(ctx, c)
	}
	result := SessionReply{Owner: c.Owner, Run: c.Run, State: "interrupted"}
	err := serveSession(ctx, c, &result)
	result.fail(err)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.State = "timeout"
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	path := filepath.Join(c.Dir, "session.json")
	if err = os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

type sessionServer struct {
	telemetry       *observe.Buffer
	turn            sessionTurn
	cache           harnesskit.HistoryCache
	h               harnesskit.Harness
	target          SessionTarget
	listener        net.Listener
	mu              sync.Mutex
	iteration       context.Context
	cancelIteration context.CancelFunc
	replies         sync.RWMutex
	stopping        bool
	requireIdle     bool
	cancelID        atomic.Value
	log             sessionLog
}

func startSession(ctx context.Context, c harnesskit.Config) (harnesskit.Harness, error) {
	h, err := harnesskit.New(c)
	if err != nil {
		return nil, err
	}
	if err = h.Start(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

func serveSession(ctx context.Context, c SessionConfig, result *SessionReply) error {
	ln, err := listenSession(c.Socket)
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, b := c.Telemetry.open(ctx)
	s := sessionServer{target: c.SessionTarget, listener: ln, telemetry: b,
		requireIdle: len(c.Config.MCP) > 0 || len(c.Config.Skills.SkillNames)+len(c.Config.Skills.Env)+len(c.Config.Skills.Args) > 0}
	h, err := s.start(ctx, c.Config)
	if err != nil {
		return err
	}
	defer h.Close()
	result.SessionID = h.Status().SessionID
	result.Resume, result.History = h.Capabilities().Resume, h.Capabilities().History
	s.h = h
	s.log.touch()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { ln.Close(); h.Close() })()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for e := range h.Events() {
			s.add(e)
		}
		ln.Close()
	}()
	if c.Idle > 0 && result.Resume == harnesskit.Supported {
		go s.idle(ctx, c.Idle)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		go s.handle(conn)
	}
	h.Close()
	<-drained
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn.finish(harnesskit.ErrClosed)
	if s.stopping {
		result.State = "unloaded"
	}
	result.Outcome = h.Status().Outcome
	result.readTitle(h)
	return nil
}

func (s *sessionServer) idle(ctx context.Context, d time.Duration) {
	timer := time.NewTicker(min(d, time.Second))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if s.mu.TryLock() {
				if st := s.h.Status(); st.RequestID == "" && len(st.Permissions) == 0 && s.log.expired(st.Seq, d) {
					s.stopping = true
					s.listener.Close()
				}
				s.mu.Unlock()
			}
		}
	}
}

func (s *sessionServer) handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(35 * time.Second))
	var q SessionRequest
	if json.NewDecoder(io.LimitReader(c, sessionFrame)).Decode(&q) != nil || q.Owner != s.target.Owner || q.Run != s.target.Run {
		return
	}
	if s.cancelIteration != nil {
		s.replies.RLock()
		defer s.replies.RUnlock()
	}
	r := SessionReply{Owner: q.Owner, Run: q.Run}
	err := s.dispatch(q, &r)
	r.fail(err)
	data, _ := json.Marshal(r)
	if len(data) >= sessionFrame {
		data, _ = json.Marshal(SessionReply{Owner: q.Owner, Run: q.Run, Error: harnesskit.ErrUnsupported.Error()})
	}
	c.Write(append(data, '\n'))
	if err == nil && (q.Method == "unload" || q.Method == "remove") {
		s.listener.Close()
	}
}

func (s *sessionServer) execute(ctx context.Context, q SessionRequest, r *SessionReply) error {
	h := s.h
	if s.cancelIteration != nil && q.Method == "cancel" {
		s.cancelIteration()
		return nil
	}
	if h == nil {
		return harnesskit.ErrBusy
	}
	if q.Method == "status" || q.Method == "watch" {
		s.status(q, r)
		return nil
	}
	if q.Method == "history-page" {
		r.Paged = true
		return s.harness(ctx, "history", func() error {
			page, err := s.historyPage(q.Cursor)
			r.Events, r.Next = page.Events, page.Next
			return err
		})
	}
	if s.cancelIteration != nil {
		if q.Method != "history" {
			return s.harness(ctx, sessionActions[q.Method], func() error { return s.iterationInput(q) })
		}
		if h.Capabilities().ExclusiveHistory {
			return harnesskit.ErrBusy
		}
	}
	if !s.mu.TryLock() {
		return harnesskit.ErrBusy
	}
	defer s.mu.Unlock()
	if s.stopping {
		return harnesskit.ErrBusy
	}
	return s.harness(ctx, sessionActions[q.Method], func() error { return s.dispatchLocked(q, r) })
}

func (s *sessionServer) dispatchLocked(q SessionRequest, r *SessionReply) error {
	h := s.h
	if q.Method == "steer" {
		defer s.log.touch()
		if err := steerInput(h, q); err != nil {
			return err
		}
		r.ClientRequestID = q.ClientRequestID
		return nil
	}
	// Require an explicit turn ID to steer a thread with private resources.
	if q.Method == "send-idle" || s.requireIdle && (q.Method == "send" || q.Method == "send-request") {
		defer s.log.touch()
		session, ok := h.(interface{ SendIdle(string, string) error })
		if !ok {
			return harnesskit.ErrUnsupported
		}
		if err := session.SendIdle(q.Text, q.ClientRequestID); err != nil {
			return err
		}
		r.ClientRequestID = q.ClientRequestID
	} else if q.Method == "send" || q.Method == "send-request" {
		defer s.log.touch()
		if err := sendInput(h, q, r); err != nil {
			return err
		}
	} else {
		return s.controlSession(q, r)
	}
	if gen, ok := h.(interface{ GenerateTitle(string) }); ok && q.TitleBytes > 0 && q.TitleBytes <= len(q.Text) {
		gen.GenerateTitle(q.Text[:q.TitleBytes])
	}
	return nil
}

func (s *sessionServer) historyPage(cursor string) (harnesskit.HistoryPage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if !s.h.Capabilities().ExclusiveHistory {
		reader, ok := s.h.(interface {
			HistoryPage(context.Context, string) (harnesskit.HistoryPage, error)
		})
		if !ok {
			return harnesskit.HistoryPage{}, harnesskit.ErrUnsupported
		}
		return reader.HistoryPage(ctx, cursor)
	}
	if page, ok := s.cache.Get(s.target.Run, cursor); ok {
		return page, nil
	}
	if s.cancelIteration != nil || !s.mu.TryLock() {
		return harnesskit.HistoryPage{}, harnesskit.ErrBusy
	}
	if s.stopping {
		s.mu.Unlock()
		return harnesskit.HistoryPage{}, harnesskit.ErrBusy
	}
	events, err := s.h.History(ctx)
	s.mu.Unlock()
	if err != nil {
		return harnesskit.HistoryPage{}, err
	}
	return s.cache.Page(s.target.Run, events, cursor)
}

func (s *sessionServer) controlSession(q SessionRequest, r *SessionReply) error {
	h := s.h
	st := h.Status()
	switch q.Method {
	case "respond":
		return h.Respond(q.Permission, q.Choice)
	case "cancel":
		if err := h.Cancel(); err != nil {
			return err
		}
		s.cancelID.Store(st.RequestID)
	case "history":
		var err error
		r.TurnID = st.TurnID
		r.Events, err = h.History(context.Background())
		return err
	case "fork-source":
		if st.RequestID != "" || len(st.Permissions) > 0 {
			return harnesskit.ErrBusy
		}
		s.log.touch()
		r.SessionID = st.SessionID
	case "unload", "remove":
		if st.RequestID != "" || len(st.Permissions) > 0 {
			return harnesskit.ErrBusy
		}
		if q.Method == "unload" && h.Capabilities().Resume != harnesskit.Supported {
			return harnesskit.ErrUnsupported
		}
		s.stopping = true
	default:
		return harnesskit.ErrInvalid
	}
	return nil
}

func (s *sessionServer) iterationInput(q SessionRequest) error {
	caps := s.h.Capabilities()
	if s.iteration.Err() != nil {
		return harnesskit.ErrClosed
	}
	switch {
	case q.Method == "respond" && caps.PermissionMode == "ask":
		return s.h.Respond(q.Permission, q.Choice)
	case q.Method == "steer" && caps.Steering == harnesskit.Supported:
		if q.RequestID != "" {
			return steerInput(s.h, q)
		}
		return s.h.Send(q.Text)
	default:
		return harnesskit.ErrUnsupported
	}
}

func steerInput(h harnesskit.Harness, q SessionRequest) error {
	if q.RequestID == "" {
		return harnesskit.ErrBusy
	}
	session, ok := h.(interface {
		SteerRequest(string, string, string) error
	})
	if !ok {
		return harnesskit.ErrUnsupported
	}
	return session.SteerRequest(q.Text, q.ClientRequestID, q.RequestID)
}

func sendInput(h harnesskit.Harness, q SessionRequest, r *SessionReply) error {
	if q.ClientRequestID == "" {
		return h.Send(q.Text)
	}
	session, ok := h.(interface {
		SendRequest(text, clientRequestID string) error
	})
	if !ok {
		return harnesskit.ErrUnsupported
	}
	if err := session.SendRequest(q.Text, q.ClientRequestID); err != nil {
		return err
	}
	r.ClientRequestID = q.ClientRequestID
	return nil
}

func listenSession(socket string) (net.Listener, error) {
	info, err := os.Lstat(filepath.Dir(socket))
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil, harnesskit.ErrInvalid
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}

	if err = os.Chmod(socket, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (s *sessionServer) status(q SessionRequest, r *SessionReply) {
	h := s.h
	st := h.Status()
	caps := h.Capabilities()
	if s.iteration != nil && (caps.PermissionMode != "ask" || s.iteration.Err() != nil) {
		st.Permissions = nil
	}
	r.PID, r.Snapshot = st.PID, st.Snapshot
	if q.Method == "status" && s.cancelIteration == nil {
		r.readTitle(h)
	}
	r.SessionID, r.Resume, r.History, r.Steering = st.SessionID, caps.Resume, caps.History, caps.Steering
	r.State = "ready"
	if st.RequestID != "" {
		r.State = "generating"
		if len(st.Permissions) > 0 {
			r.State = "permission"
		}
		if st.RequestID == s.cancelID.Load() {
			r.State = "cancelling"
		}
	}
	s.log.read(q, r)
}
