package modkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	// callTimeout bounds a module API call other than a long poll.
	callTimeout = 30 * time.Second
	// maxEventWait is the longest wait the module API accepts.
	maxEventWait = 25 * time.Second
	// pollSlack is how much longer than the wait an events call may take.
	pollSlack = 5 * time.Second
	// maxErrorBody bounds how much of a failed answer is read.
	maxErrorBody = 64 << 10
)

// Core is the daemon's module API as a module sees it. Client implements it;
// tests fake it.
type Core interface {
	// SendMail sends a letter as the module, or, with mail.send_as, as an
	// agent or a user, and returns the letters written. A letter stored dead
	// because the inbox is full fails with an error InboxFullLetter reads.
	SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error)
	// CloseMail closes the open letters of the module's kinds the request
	// selects and returns how many it closed.
	CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error)
	// Letters reads letters of the module's kinds to one recipient.
	Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error)
	// Agents lists the agents.
	Agents(ctx context.Context) ([]modproto.AgentView, error)
	// Agent returns one agent.
	Agent(ctx context.Context, name string) (modproto.AgentView, error)
	// Groups lists the stored groups.
	Groups(ctx context.Context) ([]modproto.GroupView, error)
	// RecentAgentIterations returns up to 64 iterations of any status in rowid order.
	RecentAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error)
	// TerminalAgentIterations returns up to 64 ended iterations by end time and id.
	TerminalAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error)
	// ProjectAgentField writes one complete declared agent-field projection.
	ProjectAgentField(ctx context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
	// Runtime returns the launch environment of an agent.
	Runtime(ctx context.Context, agent string, req modproto.RuntimeRequest) (modproto.RuntimeResponse, error)
	// Events reads the events after a cursor, waiting up to wait (whole
	// seconds, at most 25) when there are none.
	Events(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error)
	// Handover reads a page of a legacy table the module takes over: at most
	// limit rows (1 to modproto.HandoverMaxLimit) after the cursor after (the
	// Next of the previous page, 0 for the first). A later page fails with
	// an error for which IsHandoverRestarted is true when the table must be
	// read again from the first page.
	Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error)
	// HandoverDone marks a legacy table as taken over.
	HandoverDone(ctx context.Context, table string) error
	// SetMailAddresses replaces the module's mail addresses with addresses
	// (<scheme>:<name> of its mail.address_schemes, at most 10 000).
	SetMailAddresses(ctx context.Context, addresses []string) error
	// AddMailAddress adds one mail address; a repeat is a no-op.
	AddMailAddress(ctx context.Context, address string) error
	// RemoveMailAddress removes one mail address of the module; an address
	// it does not hold is a no-op.
	RemoveMailAddress(ctx context.Context, address string) error
	// MailPosition returns the highest letter seq the core has written.
	MailPosition(ctx context.Context) (int64, error)
	// SetAILimits replaces the module's AI spending limits with limits (at
	// most 10 000; none removes them all) and returns how many it added,
	// changed or removed.
	SetAILimits(ctx context.Context, limits []modproto.AILimit) (changed int, err error)
	// AIUsageSum returns the AI spending of each set of label values (at
	// most 1000 sets with unique ids), by set id.
	AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error)
	// AIUsageByLabel returns the AI work per label value and agent.
	AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)
}

// CoreError is an answer of the daemon with a non-2xx status.
type CoreError struct {
	// Status is the HTTP status.
	Status int
	// Code is the error code of the envelope.
	Code string
	// Msg is the error message.
	Msg string
	// FirstSeq is error.details.first_seq of a cursor_expired answer: the
	// first sequence number the log still keeps. Zero when absent.
	FirstSeq int64
	// Details is error.details of the answer, nil when absent.
	Details map[string]any
}

func (e *CoreError) Error() string {
	return fmt.Sprintf("core answered %d %s: %s", e.Status, e.Code, e.Msg)
}

// CoreMessage is the message of the answer, for a caller that reads it by
// behaviour (tasks.Mailroom) instead of by this type.
func (e *CoreError) CoreMessage() string { return e.Msg }

// transportError is a failure to reach the daemon or to read its answer.
type transportError struct{ err error }

func (e *transportError) Error() string { return "core unreachable: " + e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// CoreUnreachable reports that the call never reached the core, unless it
// ended because the caller cancelled it.
func (e *transportError) CoreUnreachable() bool { return !errors.Is(e.err, context.Canceled) }

// notReadyError is the type of ErrCoreNotReady.
type notReadyError struct{}

func (notReadyError) Error() string { return "core is not ready" }

// CoreUnreachable reports that the call never reached the core.
func (notReadyError) CoreUnreachable() bool { return true }

// ErrCoreNotReady is returned by a Core that has no connection yet.
// IsUnreachable reports true for it.
var ErrCoreNotReady error = notReadyError{}

// unreachable is what an error that may not have reached the core reports;
// tasks.MailUnreachable asks the same method.
type unreachable interface{ CoreUnreachable() bool }

// IsUnreachable reports whether err is a dial or transport failure, or
// ErrCoreNotReady, as opposed to an HTTP answer of the daemon (a *CoreError,
// even a 500) or the end of the caller's context. It asks the error's
// CoreUnreachable method.
func IsUnreachable(err error) bool {
	var u unreachable
	return errors.As(err, &u) && u.CoreUnreachable() && !errors.Is(err, context.Canceled)
}

// IsCursorExpired reports whether err is the daemon's 410 cursor_expired.
func IsCursorExpired(err error) bool {
	var ce *CoreError
	return errors.As(err, &ce) && ce.Status == http.StatusGone && ce.Code == modproto.CodeCursorExpired
}

// IsNotFound reports whether err is the daemon's 404 not_found, as opposed
// to a transport failure or an answer of any other status or code.
func IsNotFound(err error) bool {
	var ce *CoreError
	return errors.As(err, &ce) && ce.Status == http.StatusNotFound && ce.Code == modproto.CodeNotFound
}

// IsHandoverRestarted reports whether err is the daemon's 409
// handover_restarted: the rowid cursor of a handover pass may point at another
// row, and the table must be read again from the first page.
func IsHandoverRestarted(err error) bool {
	var ce *CoreError
	return errors.As(err, &ce) && ce.Status == http.StatusConflict && ce.Code == modproto.CodeHandoverRestarted
}

// Client is the Core over the daemon's unix socket.
type Client struct {
	http        *http.Client
	token       string
	strictGoals bool
}

// NewClient returns a client of the module API on the daemon's unix socket,
// authenticated with the module's token.
func NewClient(daemonSocket, token string) *Client {
	return &Client{
		token: token,
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", daemonSocket)
			},
			DisableKeepAlives: true,
		}},
	}
}

// NewStrictGoalReader requires the complete current agent projection for
// private recovery. Other v1 clients can still read older agent views.
func NewStrictGoalReader(core Core) (*Client, error) {
	c, ok := core.(*Client)
	if !ok || c == nil || c.http == nil || c.http.Transport == nil {
		return nil, errors.New("private Goal recovery requires a module client")
	}
	reader := *c
	reader.strictGoals = true
	return &reader, nil
}

// do calls the module API and decodes the result of the envelope into out
// (nil skips it).
func (c *Client) do(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+modproto.APIPrefix+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &transportError{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return decodeCoreError(resp)
	}
	if path == "agents" || path == "groups" {
		// A partial list cannot establish that an agent is absent.
		if path == "agents" && resp.StatusCode != http.StatusOK {
			return errors.New("incomplete agent registry")
		}
		return decodeProjectionReply(json.NewDecoder(resp.Body), path, out)
	}
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return &transportError{err: fmt.Errorf("read answer: %w", err)}
	}
	if out == nil || len(env.Result) == 0 {
		return nil
	}
	return json.Unmarshal(env.Result, out)
}

func decodeCoreError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	ce, _ := parseCoreError(resp.StatusCode, raw)
	return ce
}

// The second result distinguishes a complete failure envelope from a fallback error.
func parseCoreError(status int, raw []byte) (*CoreError, bool) {
	var env struct {
		OK     json.RawMessage `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code    string         `json:"code"`
			Message *string        `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	ce := &CoreError{Status: status}
	if json.Unmarshal(raw, &env) == nil && env.Error.Code != "" {
		ce.Code, ce.Details = env.Error.Code, env.Error.Details
		if env.Error.Message != nil {
			ce.Msg = *env.Error.Message
		}
		if _, present := ce.Details["first_seq"]; present {
			var exact struct {
				Error struct {
					Details struct {
						First int64 `json:"first_seq"`
					}
				}
			}
			if json.Unmarshal(raw, &exact) == nil {
				ce.FirstSeq = exact.Error.Details.First
			}
		}
	} else {
		ce.Msg = strings.TrimSpace(string(raw))
	}
	return ce, string(env.OK) == "false" && env.Result == nil && ce.Code != "" && env.Error.Message != nil
}

// InboxFullLetter returns the dead letter a 409 inbox_full answer carries in
// error.details.letter; false for any other error.
func InboxFullLetter(err error) (modproto.Letter, bool) {
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != http.StatusConflict || ce.Code != modproto.CodeInboxFull {
		return modproto.Letter{}, false
	}
	raw, ok := ce.Details["letter"]
	if !ok {
		return modproto.Letter{}, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return modproto.Letter{}, false
	}
	var l modproto.Letter
	if err := json.Unmarshal(b, &l); err != nil {
		return modproto.Letter{}, false
	}
	return l, true
}

var errInvalidMailReply = errors.New("invalid mail confirmation")

// A lost answer may follow a commit. Make one request without redirects,
// and require the complete result before reporting a delivery or a count.
func (c *Client) mailResult(ctx context.Context, path string, req any, field string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := c.postNoRedirect(ctx, path, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode/100 == 2 {
			return nil, errInvalidMailReply
		}
		if send, ok := req.(modproto.MailSendRequest); ok && resp.StatusCode == http.StatusConflict {
			return nil, goalConflict(resp, send)
		}
		return nil, decodeCoreError(resp)
	}
	var ok, result json.RawMessage
	if err := decodeReplyFields(json.NewDecoder(resp.Body), errInvalidMailReply, map[string]any{"ok": &ok, "result": &result}); err != nil {
		return nil, err
	}
	value := modproto.ExactJSONFields(result, field)[field]
	if string(ok) != "true" || value == nil {
		return nil, errInvalidMailReply
	}
	return value, nil
}

// Preserve typed conflicts. Only a complete, unambiguous inbox_full reply
// containing the intended dead letter can also confirm a Goal delivery.
func goalConflict(resp *http.Response, req modproto.MailSendRequest) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	if err != nil {
		return &transportError{err: err}
	}
	if len(raw) > maxErrorBody {
		return errInvalidMailReply
	}
	ce, complete := parseCoreError(resp.StatusCode, raw)
	if ce.Code != modproto.CodeInboxFull {
		return ce
	}
	if !complete || strings.TrimSpace(ce.Msg) == "" {
		return errInvalidMailReply
	}
	env := modproto.ExactJSONFields(raw, "ok", "error")
	failure := modproto.ExactJSONFields(env["error"], "code", "message", "details")
	details := modproto.ExactJSONFields(failure["details"], "letter")
	l, valid := goalReplyLetter(details["letter"])
	if string(env["ok"]) != "false" || len(failure) != 3 || !valid || !MatchesGoalLetter(req, l, true) {
		return errInvalidMailReply
	}
	return ce
}

// Accept additive fields but reject duplicate keys and case aliases of
// identity fields before encoding/json can merge or overwrite them.
func unambiguousReplyObject(dec *json.Decoder, exact ...string) bool {
	value, valid := modproto.DecodeUniqueValue(dec, 0)
	fields, ok := value.(map[string]any)
	if !valid || !ok {
		return false
	}
	for key := range fields {
		for _, name := range exact {
			if key != name && strings.EqualFold(key, name) {
				return false
			}
		}
	}
	return true
}

func goalReplyLetter(raw json.RawMessage) (modproto.Letter, bool) {
	var l modproto.Letter
	dec := json.NewDecoder(&handoverText{r: bufio.NewReader(bytes.NewReader(raw))})
	dec.UseNumber()
	if !unambiguousReplyObject(dec, "id", "from", "to", "kind", "dead_at", "dead_reason") || json.Unmarshal(raw, &l) != nil {
		return l, false
	}
	return l, true
}

// MatchesGoalLetter checks a confirmation without comparing mutable content:
// a duplicate can return an earlier letter, including a closed or dead one.
// An inbox_full error must specifically carry the queue-limit dead letter.
func MatchesGoalLetter(req modproto.MailSendRequest, l modproto.Letter, inboxFull bool) bool {
	if inboxFull && (strings.TrimSpace(l.DeadAt) == "" || l.DeadReason != "queue_limit") {
		return false
	}
	return strings.TrimSpace(l.ID) != "" && l.From != "" && l.To != "" && l.Kind != "" &&
		l.From == req.From && l.To == req.To && l.Kind == req.Kind
}

// SendMail implements Core.
func (c *Client) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	var out modproto.MailSendResponse
	if req.IfGoal == nil {
		err := c.do(ctx, callTimeout, http.MethodPost, "mail/send", req, &out)
		return out, err
	}
	raw, err := c.mailResult(ctx, "mail/send", req, "letters")
	if err != nil {
		return out, err
	}
	var letters []json.RawMessage
	if json.Unmarshal(raw, &letters) != nil || len(letters) != 1 {
		return out, errInvalidMailReply
	}
	l, ok := goalReplyLetter(letters[0])
	if !ok || !MatchesGoalLetter(req, l, false) {
		return out, errInvalidMailReply
	}
	out.Letters = []modproto.Letter{l}
	return out, nil
}

// CloseMail implements Core.
func (c *Client) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	raw, err := c.mailResult(ctx, "mail/close", req, "closed")
	if err != nil {
		return 0, err
	}
	var n int
	if raw[0] == '-' || json.Unmarshal(raw, &n) != nil {
		return 0, errInvalidMailReply
	}
	return n, nil
}

// Letters implements Core. Empty fields of q are left out of the query.
func (c *Client) Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	v := url.Values{}
	v.Set("to", q.To)
	v.Set("kinds", strings.Join(q.Kinds, ","))
	if q.State != "" {
		v.Set("state", q.State)
	}
	if q.IdempotencyKey != "" {
		v.Set("idempotency_key", q.IdempotencyKey)
	}
	if q.Newest {
		v.Set("order", "newest")
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	var out modproto.MailLettersResponse
	err := c.do(ctx, callTimeout, http.MethodGet, "mail/letters?"+v.Encode(), nil, &out)
	return out.Letters, err
}

var errInvalidEvidence = errors.New("invalid module recovery reply")

// A cursor advance or deletion needs the entire answer from the requested
// route. Do not follow redirects or accept a prefix of a response.
func (c *Client) getEvidence(ctx context.Context, timeout time.Duration, path string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://core"+modproto.APIPrefix+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Transport.RoundTrip(req)
	if err != nil {
		return nil, &transportError{err: err}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusGone:
		return nil, evidenceFailure(resp, modproto.CodeCursorExpired)
	case http.StatusNotFound:
		return nil, evidenceFailure(resp, modproto.CodeNotFound)
	case http.StatusOK:
		dec := json.NewDecoder(&handoverText{r: bufio.NewReader(resp.Body)})
		return successResult(dec, errInvalidEvidence)
	}
	if resp.StatusCode/100 == 2 {
		return nil, errInvalidEvidence
	}
	return nil, decodeCoreError(resp)
}

func evidenceFailure(resp *http.Response, expected string) error {
	body := &io.LimitedReader{R: resp.Body, N: maxErrorBody + 1}
	env, valid := readHandoverReply(body)
	failure, _ := env["error"].(map[string]any)
	message, _ := failure["message"].(string)
	if !valid || body.N == 0 || env["ok"] != false || failure["code"] != expected || strings.TrimSpace(message) == "" {
		return errInvalidEvidence
	}
	ce := &CoreError{Status: resp.StatusCode, Code: expected, Msg: message}
	if expected == modproto.CodeNotFound {
		if len(failure) != 2 {
			return errInvalidEvidence
		}
		return ce
	}
	details, _ := failure["details"].(map[string]any)
	number, _ := details["first_seq"].(json.Number)
	first, err := number.Int64()
	if len(failure) != 3 || len(details) != 1 || err != nil || first <= 0 {
		return errInvalidEvidence
	}
	ce.FirstSeq, ce.Details = first, details
	return ce
}

func decodeGoalView(raw json.RawMessage, view *modproto.AgentView) error {
	fields := []string{"name", "incarnation", "event_after", "enabled", "group", "image", "goal_enabled",
		"goal_wait_customer_timeout_s", "goal_delivery_cooldown_s", "current_goal_task_key",
		"last_goal_delivery_at", "goal_config_revision", "policy_halted", "halted"}
	seen := modproto.ExactJSONFields(raw, append(fields, "restore_revision")...)
	delete(seen, "restore_revision")
	if len(seen) != len(fields) || json.Unmarshal(raw, view) != nil ||
		!modproto.ValidAgentName(view.Name) || !modproto.ValidAgentIncarnation(view.Incarnation) ||
		view.EventAfter < 0 || view.GoalConfigRevision > math.MaxInt64 ||
		view.RestoreRevision != nil && *view.RestoreRevision > view.GoalConfigRevision {
		return errInvalidEvidence
	}
	return nil
}

func successResult(dec *json.Decoder, invalid error) (json.RawMessage, error) {
	var ok, result json.RawMessage
	if err := decodeReplyFields(dec, invalid, map[string]any{"ok": &ok, "result": &result}); err != nil {
		return nil, err
	}
	if string(ok) != "true" {
		return nil, invalid
	}
	return result, nil
}

// A second result could overwrite a populated list with [] and authorize cleanup.
// Check the envelope and agent identities before typed decoding.
func decodeProjectionReply(dec *json.Decoder, path string, out any) error {
	invalid := errors.New("invalid projection reply")
	result, err := successResult(dec, invalid)
	if err != nil {
		return err
	}
	if path == "agents" {
		rows := json.NewDecoder(bytes.NewReader(result))
		rows.UseNumber()
		if start, err := rows.Token(); err != nil || start != json.Delim('[') {
			return invalid
		}
		for rows.More() {
			if !unambiguousReplyObject(rows, "name", "incarnation", "event_after") {
				return invalid
			}
		}
	}
	return json.Unmarshal(result, out)
}

// decodeReplyFields reads exactly one object with each named field present
// once. Consume the destination map so a repeated field has no destination.
func decodeReplyFields(dec *json.Decoder, invalid error, fields map[string]any) error {
	start, err := dec.Token()
	if err != nil {
		return &transportError{err: err}
	}
	if start != json.Delim('{') {
		return invalid
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return &transportError{err: err}
		}
		name, ok := key.(string)
		if !ok || fields[name] == nil {
			return invalid
		}
		if err := dec.Decode(fields[name]); err != nil {
			return &transportError{err: err}
		}
		delete(fields, name)
	}
	if _, err := dec.Token(); err != nil {
		return &transportError{err: err}
	}
	if _, err := dec.Token(); err != io.EOF {
		if err != nil {
			return &transportError{err: err}
		}
		return invalid
	}
	if len(fields) != 0 {
		return invalid
	}
	return nil
}

// Only an explicit empty list confirms that no entries remain.
func projectionList[T any](ctx context.Context, c *Client, path string, name func(*T) string) ([]T, error) {
	var out []T
	if err := c.do(ctx, callTimeout, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return checkProjectionList(out, path, name)
}

func checkProjectionList[T any](out []T, path string, name func(*T) string) ([]T, error) {
	if out == nil {
		return nil, fmt.Errorf("missing %s list", path)
	}
	seen := make(map[string]bool, len(out))
	for i := range out {
		n := name(&out[i])
		if n == "" || seen[n] {
			return nil, fmt.Errorf("missing or duplicate name in %s list", path)
		}
		seen[n] = true
	}
	return out, nil
}

// Agents implements Core.
func (c *Client) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	name := func(a *modproto.AgentView) string { return a.Name }
	if !c.strictGoals {
		return projectionList(ctx, c, "agents", name)
	}
	result, err := c.getEvidence(ctx, callTimeout, "agents")
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if json.Unmarshal(result, &rows) != nil || rows == nil {
		return nil, errInvalidEvidence
	}
	views := make([]modproto.AgentView, len(rows))
	ids := make(map[string]bool, len(rows))
	for i, row := range rows {
		if decodeGoalView(row, &views[i]) != nil || ids[views[i].Incarnation] {
			return nil, errInvalidEvidence
		}
		ids[views[i].Incarnation] = true
	}
	return checkProjectionList(views, "agents", name)
}

// Agent implements Core.
func (c *Client) Agent(ctx context.Context, name string) (modproto.AgentView, error) {
	var out modproto.AgentView
	path := "agents/" + url.PathEscape(name)
	if !c.strictGoals {
		err := c.do(ctx, callTimeout, http.MethodGet, path, nil, &out)
		return out, err
	}
	if !modproto.ValidAgentName(name) {
		return out, errInvalidEvidence
	}
	result, err := c.getEvidence(ctx, callTimeout, path)
	if err != nil {
		return out, err
	}
	if decodeGoalView(result, &out) != nil || out.Name != name {
		return modproto.AgentView{}, errInvalidEvidence
	}
	return out, nil
}

// Groups implements Core.
func (c *Client) Groups(ctx context.Context) ([]modproto.GroupView, error) {
	return projectionList(ctx, c, "groups", func(g *modproto.GroupView) string { return g.Name })
}

// RecentAgentIterations implements Core.
func (c *Client) RecentAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	var out []modproto.IterationView
	err := c.do(ctx, callTimeout, http.MethodGet, "agents/"+url.PathEscape(name)+"/iterations", nil, &out)
	return out, err
}

// TerminalAgentIterations implements Core.
func (c *Client) TerminalAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	var out []modproto.IterationView
	err := c.do(ctx, callTimeout, http.MethodGet, "agents/"+url.PathEscape(name)+"/iterations/terminal", nil, &out)
	return out, err
}

// ProjectAgentField implements Core.
func (c *Client) ProjectAgentField(ctx context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	var out modproto.AgentView
	path := "agents/" + url.PathEscape(agent) + "/fields/" + url.PathEscape(field)
	err := c.do(ctx, callTimeout, http.MethodPut, path, req, &out)
	return out, err
}

// Runtime implements Core.
func (c *Client) Runtime(ctx context.Context, agent string, req modproto.RuntimeRequest) (modproto.RuntimeResponse, error) {
	var out modproto.RuntimeResponse
	err := c.do(ctx, callTimeout, http.MethodPost, "agents/"+url.PathEscape(agent)+"/runtime", req, &out)
	return out, err
}

// Events implements Core. wait is sent as whole seconds, at most 25.
func (c *Client) Events(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
	wait = min(max(wait, 0), maxEventWait)
	q := url.Values{}
	q.Set("after", strconv.FormatInt(after, 10))
	if len(types) > 0 {
		q.Set("types", strings.Join(types, ","))
	}
	q.Set("wait_s", strconv.Itoa(int(wait/time.Second)))
	result, err := c.getEvidence(ctx, wait+pollSlack, "events?"+q.Encode())
	if err != nil {
		return nil, err
	}
	raw := modproto.ExactJSONFields(result, "events")["events"]
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, errInvalidEvidence
	}
	events := make([]modproto.Event, len(rows))
	for i, row := range rows {
		if !decodeEventRow(row, &events[i]) || events[i].Seq <= after ||
			len(types) > 0 && !slices.Contains(types, events[i].Type) {
			return nil, errInvalidEvidence
		}
		after = events[i].Seq
	}
	return events, nil
}

// Preserve the SDK's float64 data for other event consumers. Configuration
// revisions must reach the reader intact even beyond 2^53.
func decodeEventRow(raw json.RawMessage, e *modproto.Event) bool {
	fields := modproto.ExactJSONFields(raw, "seq", "type", "agent", "ts", "data", "id", "version")
	if json.Unmarshal(fields["seq"], &e.Seq) != nil || e.Seq <= 0 ||
		json.Unmarshal(fields["type"], &e.Type) != nil || e.Type == "" ||
		json.Unmarshal(fields["agent"], &e.Agent) != nil ||
		json.Unmarshal(fields["ts"], &e.TS) != nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, e.TS); err != nil {
		return false
	}
	data := fields["data"]
	if strings.HasPrefix(e.Type, "module.") {
		if json.Unmarshal(fields["id"], &e.ID) != nil || e.ID == "" || json.Unmarshal(fields["version"], &e.Version) != nil || e.Version <= 0 || e.Agent != "" {
			return false
		}
		if data == nil {
			e.Data = map[string]any{}
			return true
		}
		e.Data = modproto.EventObject(data)
		return e.Data != nil
	}
	if fields["id"] != nil || fields["version"] != nil {
		return false
	}
	if e.Type != modproto.EventAgentConfigChanged {
		return data == nil || json.Unmarshal(data, &e.Data) == nil
	}
	if len(modproto.ExactJSONFields(data, "field", "enabled", "goal_config_revision")) != 3 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&e.Data) != nil {
		return false
	}
	_, valid := GoalConfigChange(e.Data)
	return valid
}

// GoalConfigChange verifies the exact payload of agent.config_changed.
// An absent flag cannot establish a disable. Revisions must fit SQLite.
func GoalConfigChange(data map[string]any) (modproto.AgentConfigChanged, bool) {
	enabled, ok := data["enabled"].(bool)
	number, _ := data["goal_config_revision"].(json.Number)
	revision, err := number.Int64()
	if len(data) != 3 || data["field"] != "goal_enabled" || !ok || err != nil || revision <= 0 {
		return modproto.AgentConfigChanged{}, false
	}
	return modproto.AgentConfigChanged{Field: "goal_enabled", Enabled: enabled, GoalConfigRevision: uint64(revision)}, true
}

// Handover returns numeric cells as json.Number to preserve SQLite integers.
func (c *Client) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	var raw json.RawMessage
	if err := c.do(ctx, callTimeout, http.MethodGet, handoverPath(table, after, limit), nil, &raw); err != nil {
		return modproto.HandoverResponse{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out modproto.HandoverResponse
	if err := dec.Decode(&out); err != nil || out.Rows == nil {
		return modproto.HandoverResponse{}, errors.New("invalid handover page")
	}
	return out, nil
}

func handoverPath(table string, after int64, limit int) string {
	q := url.Values{}
	q.Set("after", strconv.FormatInt(after, 10))
	q.Set("limit", strconv.Itoa(limit))
	if after == 0 {
		q.Set("include_sequence", "1")
	}
	return "handover/" + url.PathEscape(table) + "?" + q.Encode()
}

// HandoverDone implements Core.
func (c *Client) HandoverDone(ctx context.Context, table string) error {
	return c.do(ctx, callTimeout, http.MethodPost, "handover/"+url.PathEscape(table)+"/done", nil, nil)
}

// SetMailAddresses implements Core.
func (c *Client) SetMailAddresses(ctx context.Context, addresses []string) error {
	if addresses == nil {
		addresses = []string{}
	}
	_, err := c.registration(ctx, "mail/addresses", modproto.MailAddressesRequest{Addresses: addresses}, "addresses", len(addresses))
	return err
}

// AddMailAddress implements Core.
func (c *Client) AddMailAddress(ctx context.Context, address string) error {
	return c.do(ctx, callTimeout, http.MethodPost, "mail/addresses", modproto.MailAddressRequest{Address: address}, nil)
}

// RemoveMailAddress implements Core.
func (c *Client) RemoveMailAddress(ctx context.Context, address string) error {
	return c.do(ctx, callTimeout, http.MethodDelete, "mail/addresses/"+url.PathEscape(address), nil, nil)
}

// MailPosition implements Core.
func (c *Client) MailPosition(ctx context.Context) (int64, error) {
	var out modproto.MailPositionResponse
	err := c.do(ctx, callTimeout, http.MethodGet, "mail/position", nil, &out)
	return out.Seq, err
}

// SetAILimits implements Core.
func (c *Client) SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error) {
	if limits == nil {
		limits = []modproto.AILimit{}
	}
	return c.registration(ctx, "ai/limits", modproto.AILimitsRequest{Limits: limits}, "limits", len(limits))
}

// A replacement may commit even if the answer is lost. Only an exact
// confirmation of the complete set lets the caller finish startup.
func (c *Client) registration(ctx context.Context, path string, body any, field string, want int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := c.sendNoRedirect(ctx, http.MethodPut, path, body)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	invalid := errors.New("invalid " + path + " confirmation")
	if resp.StatusCode/100 != 2 {
		return 0, decodeCoreError(resp)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, invalid
	}
	result, err := successResult(json.NewDecoder(resp.Body), invalid)
	if err != nil {
		return 0, err
	}
	var count *int
	changed := new(int)
	fields := map[string]any{field: &count}
	if field == "limits" {
		fields["changed"] = &changed
	}
	if err := decodeReplyFields(json.NewDecoder(bytes.NewReader(result)), invalid, fields); err != nil {
		return 0, err
	}
	if count == nil || *count != want || changed == nil || *changed < 0 {
		return 0, invalid
	}
	return *changed, nil
}

// SetIterationFocus calls POST iterations/focus (permission iteration.focus):
// it sets, or with req.Clear takes back, the lease labels and the focus key of
// the agent's running iteration and returns the live leases matched and what
// the call set. An error returns the zero answer.
func (c *Client) SetIterationFocus(ctx context.Context, req modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error) {
	var out modproto.IterationFocusResponse
	if err := c.do(ctx, callTimeout, http.MethodPost, "iterations/focus", req, &out); err != nil {
		return modproto.IterationFocusResponse{}, err
	}
	return out, nil
}

// AIUsageSum implements Core.
func (c *Client) AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error) {
	if sets == nil {
		sets = []modproto.AIUsageSet{}
	}
	var out modproto.AIUsageSumResponse
	if err := c.do(ctx, callTimeout, http.MethodPost, "ai/usage/sum", modproto.AIUsageSumRequest{Label: label, Sets: sets}, &out); err != nil {
		return nil, err
	}
	sums := make(map[string]float64, len(out.Sums))
	for _, s := range out.Sums {
		sums[s.ID] = s.CostUSD
	}
	return sums, nil
}

// AIUsageByLabel implements Core. Empty fields of q other than Label are left
// out of the query.
func (c *Client) AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	v := url.Values{}
	v.Set("label", q.Label)
	for name, value := range map[string]string{"agent": q.Agent, "since": q.Since, "until": q.Until} {
		if value != "" {
			v.Set(name, value)
		}
	}
	var out modproto.AIUsageByLabelResponse
	err := c.do(ctx, callTimeout, http.MethodGet, "ai/usage/by-label?"+v.Encode(), nil, &out)
	return out.Rows, err
}

type heldResponse struct {
	ctx   context.Context
	done  chan struct{}
	close func() error
}

func (c *Client) openLease(ctx context.Context, path string, in, out any, validate func() error) (*heldResponse, error) {
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(callTimeout, cancel)
	body, err := c.postLease(ctx, path, in)
	var dec *json.Decoder
	if err == nil {
		dec = json.NewDecoder(body)
		err = decodeLeaseReply(dec, out)
		if err == nil {
			err = validate()
		}
		if err == nil && path == workflowSourcePath {
			// Check can run before the monitor. Inspect only bytes already read by the decoder.
			var tail [2]byte
			n, _ := io.ReadFull(dec.Buffered(), tail[:])
			if n > 1 || n == 1 && tail[0] != '\n' {
				err = errors.New("unexpected data after workflow source")
			}
		}
	}
	// The deadline covers the first complete envelope only, even on a quiet build.
	if !timer.Stop() {
		err = &transportError{err: context.DeadlineExceeded}
	} else if ctx.Err() != nil {
		err = &transportError{err: ctx.Err()}
	}
	if err != nil {
		cancel()
		if body != nil {
			body.Close()
		}
		return nil, err
	}
	lease := &heldResponse{
		ctx:  ctx,
		done: make(chan struct{}),
		close: sync.OnceValue(func() error {
			cancel()
			return body.Close()
		}),
	}
	go lease.monitor(io.MultiReader(dec.Buffered(), body))
	return lease, nil
}

func (l *heldResponse) monitor(stream io.Reader) {
	defer close(l.done)
	defer l.close()
	// The encoder may leave one newline. Any other byte, EOF or error ends the lease.
	var b [1]byte
	if _, err := io.ReadFull(stream, b[:]); err == nil && b[0] == '\n' {
		_, _ = io.ReadFull(stream, b[:])
	}
}

func (c *Client) leaseCall(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	body, err := c.postLease(ctx, path, in)
	if err != nil {
		return err
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	if err := decodeLeaseReply(dec, out); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return errors.New("extra lease reply")
		}
		return &transportError{err: err}
	}
	if err := ctx.Err(); err != nil {
		return &transportError{err: err}
	}
	return nil
}

func (c *Client) postNoRedirect(ctx context.Context, path string, in any) (*http.Response, error) {
	return c.sendNoRedirect(ctx, http.MethodPost, path, in)
}

func (c *Client) sendNoRedirect(ctx context.Context, method, path string, in any) (*http.Response, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	return c.sendBodyNoRedirect(ctx, method, path, "application/json", bytes.NewReader(b), int64(len(b)))
}

func (c *Client) sendBodyNoRedirect(ctx context.Context, method, path, media string, body io.Reader, length int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+modproto.APIPrefix+path, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = length
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", media)
	// RoundTrip avoids redirect handling. A lost reply may already have committed.
	resp, err := c.http.Transport.RoundTrip(req)
	if err != nil {
		return nil, &transportError{err: err}
	}
	return resp, nil
}

func (c *Client) postLease(ctx context.Context, path string, in any) (io.ReadCloser, error) {
	resp, err := c.postNoRedirect(ctx, path, in)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		if path == workflowSourcePath && resp.StatusCode == http.StatusConflict {
			return nil, workflowSourceConflict(resp)
		}
		return nil, decodeCoreError(resp)
	}
	return resp.Body, nil
}

func decodeLeaseReply(dec *json.Decoder, out any) error {
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := dec.Decode(&env); err != nil {
		return &transportError{err: fmt.Errorf("read answer: %w", err)}
	}
	if !env.OK || env.Error != nil || len(env.Result) == 0 {
		return errors.New("invalid lease reply")
	}
	return json.Unmarshal(env.Result, out)
}

// postRead accepts one complete, bounded reply. A failed connection to core
// cannot establish whether the provider is available.
func (c *Client) postRead(ctx context.Context, timeout time.Duration, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	resp, err := c.postNoRedirect(ctx, path, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeServiceReply(ctx, resp, out)
}

func decodeServiceReply(ctx context.Context, resp *http.Response, out any) error {
	return decodeBoundedReply(ctx, resp, out, modproto.MaxServiceResponseBody)
}

func decodeBoundedReply(ctx context.Context, resp *http.Response, out any, limit int64) error {
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode < 300 || resp.StatusCode > 599 {
			return fmt.Errorf("unexpected module API status %d", resp.StatusCode)
		}
		limit = modproto.MaxServiceErrorBody
	}
	if resp.ContentLength > limit {
		return errors.New("module API response too large")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return &transportError{err: err}
	}
	if int64(len(raw)) > limit {
		return errors.New("module API response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return modproto.DecodeServiceError(raw, resp.StatusCode)
	}
	return modproto.DecodeServiceResult(raw, out)
}
