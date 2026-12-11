package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// fakeCore is an in-memory modkit.Core for the module tests. Handover rows are
// passed through JSON when they are set, so the module sees what the real
// client delivers (numbers as float64). Later tasks extend it with runtime,
// mail, agents and event behaviour; keep every field behind mu.
type fakeCore struct {
	mu sync.Mutex

	// calls records every call as "<method>" or "<method> <argument>", in order.
	calls []string

	// Handover state, per table.
	rows map[string][]map[string]any
	done map[string]bool
	// handoverErr and doneErr are returned by the next call for the table, once.
	handoverErr map[string]error
	doneErr     map[string]error
	// pageLimits records the limit of every Handover call.
	pageLimits []int
	// pageErr is returned once by the next Handover call for a page after
	// the first one.
	pageErr error
	// pageErrAlways, while set, is returned by every Handover call for a page
	// after the first one.
	pageErrAlways error

	// Mail, agents, runtime and events.
	sentMail []modproto.MailSendRequest
	// mailErr is returned by the next SendMail calls, one per call; the
	// request is recorded either way, as a sent attempt.
	mailErr []error
	agents  []modproto.AgentView
	events  []modproto.Event
	// eventsErr are returned by the next Events calls, one per call;
	// agentsErr, while set, is returned by Agents.
	eventsErr []error
	agentsErr error
	// cursorRule makes Events answer cursor_expired like the daemon: for a
	// cursor before the first kept event or after the last issued one
	// (lastSeq, or the largest seq of events when that is larger).
	cursorRule bool
	lastSeq    int64
	// runtime is the launch environment per agent; Argv of the answer is the
	// requested argv. runtimeErr, while set for an agent, is returned instead.
	runtime     map[string]modproto.RuntimeResponse
	runtimeErr  map[string]error
	runtimeReqs []modproto.RuntimeRequest
}

// addAgent makes name a known agent whose runtime has agentDir as its agent
// directory and cwd as its working directory.
func (f *fakeCore) addAgent(name, agentDir, cwd string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agents = append(f.agents, modproto.AgentView{Name: name, Enabled: true})
	if f.runtime == nil {
		f.runtime = map[string]modproto.RuntimeResponse{}
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cwd}
	f.runtime[name] = modproto.RuntimeResponse{Cwd: cwd, Env: env, AgentDir: agentDir}
}

// addEvent appends an event to the log the fake serves.
func (f *fakeCore) addEvent(e modproto.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

// setRuntimeErr makes Runtime of agent fail with err; nil clears it.
func (f *fakeCore) setRuntimeErr(agent string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runtimeErr == nil {
		f.runtimeErr = map[string]error{}
	}
	if err == nil {
		delete(f.runtimeErr, agent)
		return
	}
	f.runtimeErr[agent] = err
}

// failMail makes the next SendMail calls fail with errs, in order.
func (f *fakeCore) failMail(errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mailErr = append(f.mailErr, errs...)
}

// mail returns a copy of the recorded SendMail requests.
func (f *fakeCore) mail() []modproto.MailSendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]modproto.MailSendRequest(nil), f.sentMail...)
}

// countCalls returns how many recorded calls equal call.
func (f *fakeCore) countCalls(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

var _ modkit.Core = (*fakeCore)(nil)

func newFakeCore() *fakeCore {
	return &fakeCore{
		rows:        map[string][]map[string]any{},
		done:        map[string]bool{},
		handoverErr: map[string]error{},
		doneErr:     map[string]error{},
	}
}

// setRows sets the rows the core hands over for table, as the client would
// decode them from JSON.
func (f *fakeCore) setRows(t *testing.T, table string, rows []map[string]any) {
	t.Helper()
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[table] = decoded
}

// setDone marks table as handed over on the core side.
func (f *fakeCore) setDone(table string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done[table] = true
}

func (f *fakeCore) isDone(table string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.done[table]
}

// callLog returns a copy of the recorded calls.
func (f *fakeCore) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeCore) record(call string) {
	f.calls = append(f.calls, call)
}

// Handover pages the rows like the daemon: after is the position of the
// last row handed out (the fake's rowid is the position plus one).
func (f *fakeCore) Handover(_ context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Handover " + table)
	f.pageLimits = append(f.pageLimits, limit)
	if err := f.handoverErr[table]; err != nil {
		delete(f.handoverErr, table)
		return modproto.HandoverResponse{}, err
	}
	if err := f.pageErr; err != nil && after > 0 {
		f.pageErr = nil
		return modproto.HandoverResponse{}, err
	}
	if err := f.pageErrAlways; err != nil && after > 0 {
		return modproto.HandoverResponse{}, err
	}
	if f.done[table] {
		// Like the daemon: a table that was handed over gives no rows.
		return modproto.HandoverResponse{Rows: []map[string]any{}, Done: true, Next: after}, nil
	}
	rows := f.rows[table]
	start := min(int(after), len(rows))
	end := min(start+limit, len(rows))
	return modproto.HandoverResponse{Rows: rows[start:end], Next: int64(end), More: end < len(rows)}, nil
}

func (f *fakeCore) HandoverDone(_ context.Context, table string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("HandoverDone " + table)
	if err := f.doneErr[table]; err != nil {
		delete(f.doneErr, table)
		return err
	}
	f.done[table] = true
	return nil
}

func (f *fakeCore) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("SendMail")
	f.sentMail = append(f.sentMail, req)
	if len(f.mailErr) > 0 {
		err := f.mailErr[0]
		f.mailErr = f.mailErr[1:]
		return modproto.MailSendResponse{}, err
	}
	return modproto.MailSendResponse{Letters: []modproto.Letter{{From: req.From, To: req.To, Subject: req.Subject,
		Body: req.Text, Kind: req.Kind, Data: req.Data, NeedsReply: !req.Notice}}}, nil
}

// CloseMail and Letters are not used by the scripts module.
func (f *fakeCore) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, errors.New("fakeCore: CloseMail is not used")
}

func (f *fakeCore) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, errors.New("fakeCore: Letters is not used")
}

// The mail address calls are not used by the scripts module.
func (f *fakeCore) SetMailAddresses(context.Context, []string) error {
	return errors.New("fakeCore: SetMailAddresses is not used")
}

func (f *fakeCore) AddMailAddress(context.Context, string) error {
	return errors.New("fakeCore: AddMailAddress is not used")
}

func (f *fakeCore) RemoveMailAddress(context.Context, string) error {
	return errors.New("fakeCore: RemoveMailAddress is not used")
}

func (f *fakeCore) MailPosition(context.Context) (int64, error) {
	return 0, errors.New("fakeCore: MailPosition is not used")
}

// The AI calls are not used by the scripts module.
func (f *fakeCore) SetAILimits(context.Context, []modproto.AILimit) (int, error) {
	return 0, errors.New("fakeCore: SetAILimits is not used")
}

func (f *fakeCore) AIUsageSum(context.Context, string, []modproto.AIUsageSet) (map[string]float64, error) {
	return nil, errors.New("fakeCore: AIUsageSum is not used")
}

func (f *fakeCore) AIUsageByLabel(context.Context, modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return nil, errors.New("fakeCore: AIUsageByLabel is not used")
}

func (f *fakeCore) Agents(context.Context) ([]modproto.AgentView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Agents")
	if f.agentsErr != nil {
		return nil, f.agentsErr
	}
	return append([]modproto.AgentView(nil), f.agents...), nil
}

func (f *fakeCore) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Agent " + name)
	for _, a := range f.agents {
		if a.Name == name {
			return a, nil
		}
	}
	return modproto.AgentView{}, &modkit.CoreError{Status: 404, Code: "not_found", Msg: "agent not found"}
}

// Group and iteration reads are not used by the scripts module.
func (f *fakeCore) Groups(context.Context) ([]modproto.GroupView, error) {
	return nil, errors.New("fakeCore: Groups is not used")
}

func (f *fakeCore) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, errors.New("fakeCore: RecentAgentIterations is not used")
}

func (f *fakeCore) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, errors.New("fakeCore: TerminalAgentIterations is not used")
}

func (f *fakeCore) ProjectAgentField(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	return modproto.AgentView{}, errors.New("fakeCore: ProjectAgentField is not used")
}

func (f *fakeCore) Runtime(_ context.Context, agent string, req modproto.RuntimeRequest) (modproto.RuntimeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Runtime " + agent)
	f.runtimeReqs = append(f.runtimeReqs, req)
	if err := f.runtimeErr[agent]; err != nil {
		return modproto.RuntimeResponse{}, err
	}
	resp, ok := f.runtime[agent]
	if !ok {
		return modproto.RuntimeResponse{}, errors.New("fakeCore: Runtime is not programmed")
	}
	resp.Env = append([]string(nil), resp.Env...)
	resp.Argv = append([]string(nil), req.Argv...)
	return resp, nil
}

// expired is the daemon's cursor rule over the fake log. The caller holds mu.
func (f *fakeCore) expired(after int64) error {
	last := f.lastSeq
	first := int64(0)
	for _, e := range f.events {
		last = max(last, e.Seq)
		if first == 0 || e.Seq < first {
			first = e.Seq
		}
	}
	if first == 0 {
		first = last + 1
	}
	if after+1 < first || after > last {
		return &modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, Msg: "expired", FirstSeq: first}
	}
	return nil
}

func (f *fakeCore) Events(_ context.Context, after int64, _ []string, _ time.Duration) ([]modproto.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Events")
	if len(f.eventsErr) > 0 {
		err := f.eventsErr[0]
		f.eventsErr = f.eventsErr[1:]
		return nil, err
	}
	if f.cursorRule {
		if err := f.expired(after); err != nil {
			return nil, err
		}
	}
	var out []modproto.Event
	for _, e := range f.events {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out, nil
}
