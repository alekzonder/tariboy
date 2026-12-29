package harnesskit

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

type PermissionOption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Decision string `json:"decision"`
	Scope    string `json:"scope"`
}

var permissionOptions = []PermissionOption{
	{"allow", "Allow once", "allow", "once"},
	{"allow_session", "Allow for this session", "allow", "session"},
	{"allow_always", "Always allow", "allow", "always"},
	{"cancel", "Cancel turn", "cancel", "turn"},
	{"deny", "Deny once", "deny", "once"},
	{"deny_always", "Always deny", "deny", "always"},
}

type Event struct {
	Category                                                       string             `json:",omitempty"`
	Options                                                        []PermissionOption `json:",omitempty"`
	ClientRequestID                                                string             `json:"client_request_id,omitempty"`
	OutputPreview                                                  string             `json:",omitempty"`
	DurationMS                                                     *int64             `json:",omitempty"`
	Call                                                           string             `json:",omitempty"`
	Command                                                        string             `json:",omitempty"`
	Detail                                                         string             `json:",omitempty"`
	ExitCode                                                       *int               `json:",omitempty"`
	Seq                                                            uint64
	Kind, SessionID, RequestID, Text, Status, PermissionID, ItemID string
	Choices                                                        []string
}

type Session struct {
	autoTitle                            *codexTitle
	title                                *string
	listTitles                           bool
	titleRead                            context.CancelFunc
	life                                 lifecycle
	lifecycleEvents                      bool
	iteration, submitted, accepted       bool
	claude                               *claudeState
	mu                                   sync.Mutex
	once                                 sync.Once
	stdin                                io.WriteCloser
	stdout                               io.ReadCloser
	pid, serial                          int
	closed, done                         chan struct{}
	pending                              map[string]func(frame)
	events                               chan Event
	seq                                  uint64
	progressed                           bool
	suppressACPEcho                      bool
	acpEchoSuppressed                    map[string]bool
	caps                                 Capabilities
	codex, loading, starting, cancelling bool
	cwd, id, turn, turnID, outcome       string
	configuredModel, skillPrefix         string
	errorCode, errorMessage              string
	permissions                          map[string]approval
	toolStarts                           map[string]time.Time
	replay                               []Event
}
type approval struct {
	id      json.RawMessage
	options map[string]string
	event   Event
	input   object
}

func Open(ctx context.Context, c Config) (*Session, error) {
	s, err := newSession(c)
	if err != nil {
		return nil, err
	}
	if err = s.Start(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) ID() string           { return s.id }
func (s *Session) Events() <-chan Event { return s.events }

type Snapshot struct {
	Accepted     bool
	Outcome      string
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	Seq          uint64
	RequestID    string
	TurnID       string // Native Codex turn, retained through completion.
	Permissions  []Event
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Session) snapshotLocked() Snapshot {
	state := Snapshot{Accepted: s.accepted, Seq: s.seq, RequestID: s.turn, TurnID: s.turnID}
	if s.turn == "" {
		state.Outcome = s.outcome
		if s.outcome == "failed" {
			state.ErrorCode, state.ErrorMessage = s.errorCode, s.errorMessage
		}
	}
	for _, p := range s.permissions {
		e := p.event
		e.Choices = slices.Clone(e.Choices)
		e.Options = slices.Clone(e.Options)
		state.Permissions = append(state.Permissions, e)
	}
	slices.SortFunc(state.Permissions, func(a, b Event) int { return cmp.Compare(a.Seq, b.Seq) })
	return state
}

func (s *Session) emit(e Event) {
	e.SessionID = s.id
	if s.loading {
		e.Seq = uint64(len(s.replay)) + 1
		s.replay = append(s.replay, e)
		return
	}
	if s.turn == "" {
		return
	}
	e.RequestID = s.turn
	if e.ItemID != "" {
		switch e.Kind {
		case "tool":
			if s.toolStarts == nil {
				s.toolStarts = make(map[string]time.Time)
			}
			if _, ok := s.toolStarts[e.ItemID]; !ok {
				s.toolStarts[e.ItemID] = time.Now()
			}
		case "result":
			if start, ok := s.toolStarts[e.ItemID]; ok && e.DurationMS == nil {
				e.DurationMS = new(time.Since(start).Milliseconds())
			}
			delete(s.toolStarts, e.ItemID)
		}
	}
	s.progressed = true
	s.publish(e)
}

func (s *Session) publish(e Event) {
	s.seq++
	e.Seq = s.seq
	select {
	case s.events <- e:
	default:
		// Preserve the newest state and let the next sequence number expose loss.
		select {
		case <-s.events:
		default:
		}
		s.events <- e
	}
}

func (s *Session) finish(kind, status string) {
	if kind == "done" && status != "cancelled" && status != "interrupted" {
		s.accepted = true
	}
	s.outcome = status
	e := Event{Kind: kind, Status: status}
	if kind == "error" && status == "failed" && !s.iteration && s.codex {
		e = codexTurnError(s.turn, s.errorCode)
	}
	s.emit(e)
	s.turn = ""
	s.toolStarts = nil
	s.acpEchoSuppressed = nil
	s.cancelling = false
	clear(s.permissions)
}

func (s *Session) Send(text string) error { return s.SendRequest(text, "") }

// SendRequest attaches optional correlation metadata to this input only.
func (s *Session) SendRequest(text, clientRequestID string) error {
	return s.send("", text, clientRequestID, false)
}

// SendIdle starts a new turn only if this input cannot become a steer.
func (s *Session) SendIdle(text, clientRequestID string) error {
	return s.send("", text, clientRequestID, true)
}

// Steer never starts a turn, even if the expected request has already ended.
func (s *Session) Steer(requestID, text string) error {
	return s.SteerRequest(text, "", requestID)
}

// SteerRequest attaches input correlation to an existing turn only.
func (s *Session) SteerRequest(text, clientRequestID, requestID string) error {
	if requestID == "" {
		return ErrInvalid
	}
	return s.send(requestID, text, clientRequestID, false)
}

func (s *Session) canSend(expected string) bool {
	if s.starting || s.cancelling || s.loading || len(s.permissions) > 0 {
		return false
	}
	if expected != "" && expected != s.turn {
		return false
	}
	if s.turn != "" {
		return s.caps.Steering == Supported
	}
	return !s.iteration || !s.submitted
}

func (s *Session) send(expected, text, clientRequestID string, idleOnly bool) error {
	if !s.ready() {
		return ErrClosed
	}
	if text == "" {
		return ErrInvalid
	}
	s.mu.Lock()
	if idleOnly && s.turn != "" || !s.canSend(expected) {
		s.mu.Unlock()
		return ErrBusy
	}
	turn := s.turn
	if turn == "" {
		text = s.skillPrefix + text
		s.skillPrefix = ""
		s.submitted = true
		s.accepted = false
		s.turnID = ""
		s.outcome = ""
		s.errorCode, s.errorMessage = "", ""
	}
	prompt := Event{Kind: "user", ClientRequestID: clientRequestID, Text: text, SessionID: s.id, RequestID: turn}
	input := []object{{"type": "text", "text": text}}
	if !s.codex && turn == "" {
		s.progressed = false
		s.turn = "req_" + uuid.NewString()
		prompt.RequestID = s.turn
		var err error
		if s.claude != nil {
			err = s.sendClaude(text)
		} else {
			s.suppressACPEcho = clientRequestID != ""
			err = s.request("session/prompt", object{"sessionId": s.id, "prompt": input}, s.acpDone)
		}
		if err != nil {
			s.turn = ""
		} else if clientRequestID != "" {
			// A local write is not evidence the model has made progress.
			s.publish(prompt)
		}
		s.mu.Unlock()
		return err
	}
	s.starting = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.starting = false; s.mu.Unlock() }()
	ctx := context.Background()
	if !s.codex {
		r, err := s.callInput(ctx, prompt, "_session/steering", object{"sessionId": s.id, "prompt": input, "_meta": object{"steering": object{"idleBehavior": "promptRequired"}}})
		if err == nil && str(r, "outcome") != "injected" {
			return ErrRejected
		}
		return err
	}
	p := object{"threadId": s.id, "input": input}
	if turn != "" {
		p["expectedTurnId"] = turn
		_, err := s.callInput(ctx, prompt, "turn/steer", p)
		return err
	}
	if s.caps.Effort != "" {
		p["effort"] = s.caps.Effort
	}
	r, err := s.callInput(ctx, prompt, "turn/start", p)
	if err == nil && str(child(r, "turn"), "id") == "" {
		s.stop()
		return ErrClosed
	}
	return err
}

func (s *Session) Cancel() error {
	if !s.ready() {
		return ErrClosed
	}
	s.mu.Lock()
	if s.turn == "" || s.cancelling {
		s.mu.Unlock()
		return ErrBusy
	}
	s.cancelling = true
	if s.claude != nil {
		defer s.mu.Unlock()
		clear(s.permissions)
		return s.claudeControl("interrupt", s.turn)
	}
	for id, p := range s.permissions {
		delete(s.permissions, id)
		result := object{"decision": "cancel"}
		if !s.codex {
			result = object{"outcome": object{"outcome": "cancelled"}}
		}
		if err := s.write(object{"id": p.id, "result": result}); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	if !s.codex {
		defer s.mu.Unlock()
		return s.write(object{"method": "session/cancel", "params": object{"sessionId": s.id}})
	}
	turn := s.turn
	s.mu.Unlock()
	_, err := s.call(context.Background(), "turn/interrupt", object{"threadId": s.id, "turnId": turn})
	if err != nil {
		s.mu.Lock()
		if s.turn == turn {
			s.cancelling = false
		}
		s.mu.Unlock()
	}
	return err
}

func (s *Session) permission(f frame) bool {
	if s.codex {
		return s.codexPermission(f)
	}
	return s.acpPermission(f)
}

func (s *Session) ask(a approval, e Event) bool {
	// Keep the full set of actionable permissions within 512 KiB plus array separators.
	const maxMetadata = 8 << 10
	if len(s.permissions) >= 64 || len(a.id) > maxMetadata || len(e.ItemID)+len(s.id)+len(s.turn) > maxMetadata {
		return false
	}
	id := "perm_" + uuid.NewString()
	e.Kind, e.PermissionID, e.Text = "permission", id, e.Category
	for _, option := range permissionOptions {
		if _, ok := a.options[option.ID]; !ok {
			continue
		}
		e.Options = append(e.Options, option)
		// Older clients cannot distinguish persistent grants from one-time choices.
		if option.Scope == "once" {
			e.Choices = append(e.Choices, option.ID)
		}
	}
	e.Seq = s.seq + 1
	e.SessionID = s.id
	e.RequestID = s.turn
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > maxMetadata {
		return false
	}
	a.event = e
	s.permissions[id] = a
	e.Choices = slices.Clone(e.Choices)
	e.Options = slices.Clone(e.Options)
	s.emit(e)
	return true
}

func (s *Session) Respond(id, choice string) error {
	if !s.ready() {
		return ErrClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.permissions[id]
	if !ok || p.event.RequestID != s.turn || s.cancelling {
		return ErrInvalid
	}
	v, ok := p.options[choice]
	if !ok {
		return ErrInvalid
	}
	err := s.writeDecision(p, v)
	// ErrInvalid precedes any write. An uncertain delivery must still retire the request.
	if err == ErrInvalid {
		return err
	}
	if s.codex && v == "cancel" {
		s.cancelling = true
		clear(s.permissions)
	} else {
		delete(s.permissions, id)
	}
	return err
}

func (s *Session) writeDecision(p approval, v string) error {
	if s.claude != nil {
		return s.claudeRespond(p, v)
	}
	result := object{"decision": v}
	if !s.codex {
		result = object{"outcome": object{"outcome": "selected", "optionId": v}}
	}
	return s.write(object{"id": p.id, "result": result})
}

func (s *Session) History(ctx context.Context) ([]Event, error) {
	events, err := s.history(ctx)
	if err == nil && s.codex {
		s.mu.Lock()
		s.refreshTitleLocked()
		s.mu.Unlock()
	}
	return events, err
}

func (s *Session) history(ctx context.Context) ([]Event, error) {
	if !s.ready() {
		return nil, ErrClosed
	}
	if s.codex {
		return s.codexHistory(ctx)
	}
	if s.caps.History != Supported {
		return nil, ErrUnsupported
	}
	if s.claude != nil {
		events, title, err := claudeHistory(ctx, s.claude.dir, s.id)
		if err == nil && title != nil {
			s.mu.Lock()
			s.title = title
			s.mu.Unlock()
		}
		return events, err
	}
	s.mu.Lock()
	if s.loading || s.starting || s.turn != "" {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.loading = true
	s.mu.Unlock()
	_, err := s.call(ctx, "session/load", s.acpParams(nil))
	s.mu.Lock()
	defer s.mu.Unlock()
	replay := s.replay
	s.loading = false
	s.replay = nil
	if err != nil {
		return nil, err
	}
	return replay, nil
}

func connect(ctx context.Context, c Config) (*Session, error) {
	s, err := newSession(c)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = s.start(c); err != nil {
		return nil, err
	}
	s.life.state = "running"
	s.caps.Installed = true
	return s, nil
}

// ReadHistory queries an existing session without sending input. ACP requires
// exclusive ownership for the duration of session/load.
func ReadHistory(ctx context.Context, c Config) ([]Event, error) {
	events, _, err := c.readHistory(ctx, false)
	return events, err
}

// ReadHistoryWithTitle reuses the offline history reader for optional metadata.
func (c Config) ReadHistoryWithTitle(ctx context.Context) ([]Event, *string, error) {
	return c.readHistory(ctx, true)
}

func (c Config) readHistory(ctx context.Context, withTitle bool) ([]Event, *string, error) {
	c.MCP = nil
	c.DisabledNativeMCP = nil
	c.Skills = SkillLaunchConfig{}
	if c.SessionID == "" {
		return nil, nil, ErrInvalid
	}
	if c.Harness == "claude" {
		if err := c.Validate(ctx); err != nil {
			return nil, nil, err
		}
		return claudeHistory(ctx, claudeDir(c), c.SessionID)
	}
	s, err := c.historySession(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer s.Close()
	events, err := s.history(ctx)
	if err == nil && withTitle && (s.codex || s.listTitles) && s.SessionTitle() == nil {
		s.lookupTitle(ctx, nil)
	}
	return events, s.SessionTitle(), err
}

func (c Config) historySession(ctx context.Context) (*Session, error) {
	s, err := connect(ctx, c)
	if err != nil {
		return nil, err
	}

	if s.codex {
		err = s.initCodex(ctx)
	} else {
		_, err = s.initACP(ctx)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
