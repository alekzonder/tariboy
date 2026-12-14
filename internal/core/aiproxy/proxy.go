package aiproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/tidy"
)

// Exchange carries one request through the middleware chain.
type Exchange struct {
	R              *http.Request
	W              http.ResponseWriter
	Provider       string // a Provider value
	Path           string
	EscapedPath    string
	EscapedPathOK  bool
	Token          string
	Attr           Attribution
	ReqBody        []byte
	RespBody       []byte
	Streamed       bool
	Usage          Usage
	Model          string
	CostUSD        float64
	UpstreamStatus int
	Status         string // ok | budget_block | auth_error | upstream_error | rate_limited | quota_probe | client_closed
	Start          time.Time
	LatencyMs      int
	Route          *ProviderRoute
	InvalidRoute   bool
}

type Handler func(*Exchange) error
type Middleware func(Handler) Handler

// Warn is invoked when a warn-mode budget is exceeded (set by the daemon to
// publish a bus message + event). Audit records an agent-scoped audit event
// (set by the daemon to its Recorder with the real agent). Emit pushes a proxy
// SSE event. All are optional.
type Config struct {
	Tokens    *TokenRegistry
	Pricing   *Pricing
	Store     *Store
	Router    *Router // set in Task 6
	AgentsDir string
	Clock     func() time.Time
	Log       *slog.Logger
	Rand      io.Reader // request-id randomness (nil = crypto/rand)
	// GroupSnapshot resolves membership once while finalizing request metadata.
	// An error is diagnostic-only; the request remains recorded as ungrouped.
	GroupSnapshot func(agent string) (id, name string, err error)
	Activity      func(agent, iteration string, at time.Time) error

	Ingest func(AIRequest)                         // Task 7
	Emit   func(agent string, data map[string]any) // Task 9
	Warn   func(agent string, d Decision)          // Task 8/9
	Audit  func(agent, kind, dataJSON string)      // Task 9
	Budget *BudgetCache                            // Task 8
	Client *http.Client                            // Task 6 (nil = default)
	// Limits finds the exhausted limit of a lease label value. Nil skips the step.
	Limits interface {
		Check(label, value string) (ailimits.Hit, bool, error)
	}
	// LimitExhausted is told of each refusal; it returns at once.
	LimitExhausted func(agent, value string, hit ailimits.Hit)
}

type Proxy struct {
	cfg     Config
	ln      net.Listener
	server  *http.Server
	chain   Handler
	forward Handler // terminal; replaced with the real forward in Task 6
}

func New(cfg Config) *Proxy {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	p := &Proxy{cfg: cfg}
	p.forward = p.doForward
	p.rebuild()
	return p
}

// rebuild assembles the middleware chain (outer -> inner). Later tasks extend
// the middleware slice; the terminal is always p.forward (indirected so tests
// can swap it).
func (p *Proxy) rebuild() {
	terminal := func(ex *Exchange) error { return p.forward(ex) }
	mws := p.middlewares()
	h := terminal
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	p.chain = h
}

// middlewares returns the ordered chain (outer first). Authentication precedes
// the route guard so invalid attribution keeps its normal 401;
// record remains outside budget so its decisions are persisted.
func (p *Proxy) middlewares() []Middleware {
	mws := []Middleware{p.auth, p.upstreamRouteGuard, p.record}
	if p.cfg.Budget != nil {
		mws = append(mws, p.budget)
	}
	if p.cfg.Limits != nil {
		mws = append(mws, p.limits)
	}
	return mws
}

// upstreamRouteGuard rejects ambiguous path spellings for every provider and
// keeps account-bound OAuth credentials confined to the Codex endpoints served
// by the ChatGPT upstream. It runs outside record so a rejected request cannot
// create a transcript, usage row, audit, or event.
func (p *Proxy) upstreamRouteGuard(next Handler) Handler {
	return func(ex *Exchange) error {
		routeSafe := ex.EscapedPathOK && isSafeEscapedRoutePath(ex.Path, ex.EscapedPath)
		if routeSafe && !ex.InvalidRoute && (len(ex.Attr.Routes) == 0 || ex.Route != nil) && (!isChatGPTRequest(ex.R.Header) || (ex.Route == nil && isCodexRoute(ex.Path))) {
			return next(ex)
		}
		ex.Status = "auth_error"
		ex.W.Header().Set("Content-Type", "application/json")
		ex.W.WriteHeader(http.StatusBadRequest)
		ex.W.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"request path is not allowed"}}`))
		return nil
	}
}

// budget checks the cached aggregate. block over-limit short-circuits with a
// 429 (the iteration ends with a budget error); warn over-limit signals once
// and continues.
func (p *Proxy) budget(next Handler) Handler {
	return func(ex *Exchange) error {
		d := p.cfg.Budget.Check(ex.Attr.Agent)
		if !d.Over {
			return next(ex)
		}
		if d.Mode == "block" {
			ex.Status = "budget_block"
			if p.cfg.Audit != nil {
				p.cfg.Audit(ex.Attr.Agent, "budget_block",
					string(marshalJSON(struct {
						Scope string `json:"scope"`
					}{d.Scope})))
			}
			message := "budget exceeded"
			if len(d.Exhausted) > 0 {
				message += ": " + strings.Join(d.Exhausted, ", ")
			}
			writeBudgetBlock(ex, message)
			return nil
		}
		// warn: emit once, keep serving.
		if p.cfg.Warn != nil {
			p.cfg.Warn(ex.Attr.Agent, d)
		}
		return next(ex)
	}
}

// limits refuses a request whose task_id is a value of an exhausted limit a
// module registered in the core (a task budget of Tasks): the answer carries
// the limit's message, the audit event its scope. The value is checked as
// the lease carries it. A failed check lets the request through: a database
// fault never stops work.
func (p *Proxy) limits(next Handler) Handler {
	return func(ex *Exchange) error {
		if ex.Attr.TaskID == "" {
			return next(ex)
		}
		hit, over, err := p.cfg.Limits.Check(limitLabel, ex.Attr.TaskID)
		if err != nil {
			p.cfg.Log.Warn("task budget check failed", "task", ex.Attr.TaskID, "err", err)
			return next(ex)
		}
		if !over {
			return next(ex)
		}
		ex.Status = "budget_block"
		if p.cfg.Audit != nil {
			p.cfg.Audit(ex.Attr.Agent, "budget_block", string(marshalJSON(struct {
				Scope string `json:"scope"`
			}{hit.Scope})))
		}
		writeBudgetBlock(ex, hit.Message)
		if p.cfg.LimitExhausted != nil {
			p.cfg.LimitExhausted(ex.Attr.Agent, ex.Attr.TaskID, hit)
		}
		return nil
	}
}

// writeBudgetBlock answers a refused request with a 429 in the client's error
// format.
func writeBudgetBlock(ex *Exchange, message string) {
	if Provider(ex.Provider).spec().connectErrors {
		// The cursor agent CLI is a Connect client: 429 maps to
		// resource_exhausted in the Connect error JSON.
		writeJSONError(ex.W, http.StatusTooManyRequests,
			connectError{Code: "resource_exhausted", Message: message})
		return
	}
	writeJSONError(ex.W, http.StatusTooManyRequests, anthropicError("rate_limit_error", message))
}

// record runs outermost: after the chain unwinds it writes the transcript
// (bodies) and enqueues the metadata row, so blocked/errored requests are
// recorded too. Task 9 adds the SSE emit here.
func (p *Proxy) record(next Handler) Handler {
	return func(ex *Exchange) error {
		err := next(ex)
		p.persist(ex)
		return err
	}
}

func (p *Proxy) persist(ex *Exchange) {
	if pathAtOrBelow(ex.Path, "/models") || pathAtOrBelow(ex.Path, "/v1/models") {
		p.cfg.Log.Debug("proxy models request",
			"agent", ex.Attr.Agent, "iteration", ex.Attr.Iteration, "status", ex.Status)
		return
	}
	if ex.Attr.Agent == "" || ex.Attr.Iteration == "" {
		return // auth failed before attribution; nothing to attribute
	}
	id := NewRequestID(p.cfg.Rand)
	now := p.cfg.Clock()
	row, groupErr := ex.toRequest(id, now, int(now.Sub(ex.Start).Milliseconds()), p.cfg.GroupSnapshot)
	if groupErr != nil {
		p.cfg.Log.Warn("group snapshot lookup failed",
			"agent", boundedGroupDiagnostic(ex.Attr.Agent),
			"err", boundedGroupDiagnostic(groupErr.Error()))
	}
	entry := TranscriptEntry{Meta: row, Request: ex.ReqBody}
	if len(ex.RespBody) > 0 {
		entry.Response = ex.RespBody
	}
	if err := AppendTranscript(p.cfg.AgentsDir, entry); err != nil {
		p.cfg.Log.Warn("append proxy transcript", "iteration", ex.Attr.Iteration, "err", err)
	}
	if p.cfg.Ingest != nil {
		p.cfg.Ingest(row)
	}
	// Task 9 emits the proxy SSE event here.
	p.emitProxyEvent(ex, row)
}

func (ex *Exchange) toRequest(
	id string,
	now time.Time,
	latencyMs int,
	groupSnapshot func(agent string) (id, name string, err error),
) (AIRequest, error) {
	row := AIRequest{
		ID: id, TS: store.FormatTime(now), Agent: ex.Attr.Agent, Iteration: ex.Attr.Iteration,
		ImageName: ex.Attr.ImageName, ImageTag: ex.Attr.ImageTag, ImageDigest: ex.Attr.ImageDigest,
		Provider: ex.Provider, Model: ex.Model,
		InputTokens: ex.Usage.InputTokens, OutputTokens: ex.Usage.OutputTokens,
		CacheWriteTokens: ex.Usage.CacheWriteTokens, CacheReadTokens: ex.Usage.CacheReadTokens,
		CostUSD: ex.CostUSD, LatencyMs: latencyMs, Status: ex.Status, UpstreamStatus: ex.UpstreamStatus,
		TaskID: ex.Attr.TaskID, EpicID: ex.Attr.EpicID,
	}
	if groupSnapshot == nil {
		return row, nil
	}
	groupID, groupName, err := groupSnapshot(row.Agent)
	if err != nil {
		return row, err
	}
	row.GroupID, row.GroupName = groupID, groupName
	return row, nil
}

const maxGroupDiagnosticBytes = 256

func boundedGroupDiagnostic(value string) string {
	if len(value) <= maxGroupDiagnosticBytes {
		return value
	}
	return value[:maxGroupDiagnosticBytes]
}

// emitProxyEvent pushes a metadata-only proxy event (model/tokens/cost/latency/
// status). Never carries request/response bodies (spec §9, §13).
func (p *Proxy) emitProxyEvent(ex *Exchange, row AIRequest) {
	if p.cfg.Emit == nil {
		return
	}
	p.cfg.Emit(row.Agent, map[string]any{
		"request_id":         row.ID,
		"iteration_id":       row.Iteration,
		"model":              row.Model,
		"provider":           row.Provider,
		"input_tokens":       row.InputTokens,
		"output_tokens":      row.OutputTokens,
		"cache_write_tokens": row.CacheWriteTokens,
		"cache_read_tokens":  row.CacheReadTokens,
		"cost_usd":           row.CostUSD,
		"latency_ms":         row.LatencyMs,
		"status":             row.Status,
	})
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ex := &Exchange{R: r, W: w, Path: r.URL.Path, Start: p.cfg.Clock()}
	p.resolvePathToken(ex)
	p.recordActivity(ex)
	ex.Provider = providerFor(ex.Path)
	if ex.Route != nil {
		ex.Provider = ex.Route.Provider
	}
	if !Provider(ex.Provider).spec().passthrough {
		body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		tidy.Close(nil, r.Body)
		if err != nil {
			ex.Status = "upstream_error"
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"failed to read request body"}}`))
			ex.LatencyMs = int(p.cfg.Clock().Sub(ex.Start).Milliseconds())
			return
		}
		ex.ReqBody = body
	}
	_ = p.chain(ex) // the chain writes its own error response to the client
	ex.LatencyMs = int(p.cfg.Clock().Sub(ex.Start).Milliseconds())
}

func (p *Proxy) recordActivity(ex *Exchange) {
	if p.cfg.Activity == nil || ex.Attr.Agent == "" || ex.Attr.Iteration == "" {
		return
	}
	if err := p.cfg.Activity(ex.Attr.Agent, ex.Attr.Iteration, ex.Start); err != nil {
		p.cfg.Log.Warn("record proxy activity", "agent", ex.Attr.Agent, "iteration", ex.Attr.Iteration, "err", err)
	}
}

func (p *Proxy) resolvePathToken(ex *Exchange) {
	escapedPath, escapedOK := validatedEscapedPath(ex.R.URL)
	ex.EscapedPath = escapedPath
	ex.EscapedPathOK = escapedOK

	const prefix = "/_tariboy/"
	if !strings.HasPrefix(ex.R.URL.Path, prefix) {
		return
	}
	rest := strings.TrimPrefix(ex.R.URL.Path, prefix)
	i := strings.IndexByte(rest, '/')
	if i < 0 {
		return
	}
	rawTok := rest[:i]
	tok, err := url.PathUnescape(rawTok)
	if err != nil {
		return
	}
	attr, ok := p.cfg.Tokens.Resolve(tok)
	if !ok {
		return
	}
	ex.Token = tok
	ex.Attr = attr
	ex.R.URL.Path = "/" + rest[i+1:]
	ex.Path = ex.R.URL.Path
	ex.EscapedPath, ex.EscapedPathOK = tokenPathSuffix(escapedPath, tok, ex.Path)
	ex.EscapedPathOK = ex.EscapedPathOK && escapedOK
	ex.R.URL.RawPath = ""
	const routePrefix = "/_opencode/"
	if strings.HasPrefix(ex.Path, routePrefix) {
		ex.InvalidRoute = true
		if !ex.EscapedPathOK || !isSafeEscapedRoutePath(ex.Path, ex.EscapedPath) {
			return
		}
		rest := strings.TrimPrefix(ex.Path, routePrefix)
		id, suffix, found := strings.Cut(rest, "/")
		route, ok := attr.Routes[id]
		if !found || !ok {
			return
		}
		ex.Path = "/" + suffix
		ex.R.URL.Path = ex.Path
		ex.EscapedPath = ex.Path
		ex.Route = &route
		ex.InvalidRoute = false
	}
}

func validatedEscapedPath(u *url.URL) (string, bool) {
	escaped := u.RawPath
	if escaped == "" {
		escaped = u.EscapedPath()
	}
	decoded, err := url.PathUnescape(escaped)
	return escaped, err == nil && decoded == u.Path
}

func tokenPathSuffix(escapedPath, token, decodedSuffix string) (string, bool) {
	const prefix = "/_tariboy/"
	if !strings.HasPrefix(escapedPath, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(escapedPath, prefix)
	i := strings.IndexByte(rest, '/')
	if i < 0 || rest[:i] != token {
		return "", false
	}
	suffix := "/" + rest[i+1:]
	decoded, err := url.PathUnescape(suffix)
	return suffix, err == nil && decoded == decodedSuffix
}

// providerFor returns the Provider name for a request path.
func providerFor(path string) string {
	if !isSafeRoutePath(path) {
		return string(ProviderAnthropic)
	}
	switch {
	case pathAtOrBelow(path, "/models"),
		pathAtOrBelow(path, "/responses"),
		pathAtOrBelow(path, "/v1/models"),
		pathAtOrBelow(path, "/v1/responses"),
		pathAtOrBelow(path, "/v1/chat/completions"):
		return string(ProviderOpenAI)
	case isCursorRoute(path):
		return string(ProviderCursor)
	default:
		return string(ProviderAnthropic)
	}
}

func isCursorRoute(path string) bool {
	if !isSafeRoutePath(path) {
		return false
	}
	if pathAtOrBelow(path, "/auth") {
		return true
	}
	service, method, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || method == "" || strings.Contains(method, "/") {
		return false
	}
	return strings.HasPrefix(service, "agent.v1.") || strings.HasPrefix(service, "aiserver.v1.")
}

func isCodexRoute(path string) bool {
	return isSafeRoutePath(path) && (pathAtOrBelow(path, "/models") ||
		pathAtOrBelow(path, "/responses") ||
		pathAtOrBelow(path, "/v1/models") ||
		pathAtOrBelow(path, "/v1/responses"))
}

// isSafeRoutePath rejects path spellings that an HTTP client, upstream, or
// intermediary could normalize into a route outside the one selected here.
// net/http has already decoded URL.Path on ingress, so any remaining valid
// escape would be decoded only while constructing the upstream request and
// could make route selection disagree with forwarding. It validates only; it
// never rewrites the path sent by the caller.
func isSafeRoutePath(path string) bool {
	if path == "" || path[0] != '/' || hasUnsafeRouteBytes(path) {
		return false
	}
	unescaped, err := url.PathUnescape(path)
	if err != nil || unescaped != path {
		return false
	}

	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment == "." || segment == ".." {
			return false
		}
		if segment == "" && i != 0 && i != len(segments)-1 {
			return false
		}
	}
	return true
}

func isSafeEscapedRoutePath(path, escapedPath string) bool {
	if !isSafeRoutePath(path) || !utf8.ValidString(path) {
		return false
	}
	decoded, err := url.PathUnescape(escapedPath)
	if err != nil || decoded != path {
		return false
	}
	for i := 0; i < len(escapedPath); i++ {
		if escapedPath[i] != '%' {
			continue
		}
		if i+2 >= len(escapedPath) {
			return false
		}
		b, ok := decodeHexByte(escapedPath[i+1], escapedPath[i+2])
		if !ok || b < 0x80 {
			return false
		}
		i += 2
	}
	return true
}

func decodeHexByte(hi, lo byte) (byte, bool) {
	h, ok := hexNibble(hi)
	if !ok {
		return 0, false
	}
	l, ok := hexNibble(lo)
	if !ok {
		return 0, false
	}
	return h<<4 | l, true
}

func hexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func hasUnsafeRouteBytes(path string) bool {
	for i := 0; i < len(path); i++ {
		b := path[i]
		if b < 0x20 || b == 0x7f || b == '\\' || b == '?' || b == '#' {
			return true
		}
	}
	return false
}

func pathAtOrBelow(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

// auth requires per-iteration attribution from the tokenized proxy URL. Provider
// auth headers are forwarded to the upstream unchanged by doForward.
func (p *Proxy) auth(next Handler) Handler {
	return func(ex *Exchange) error {
		if ex.Attr.Agent != "" && ex.Attr.Iteration != "" {
			return next(ex)
		}
		ex.Status = "auth_error"
		ex.W.Header().Set("Content-Type", "application/json")
		ex.W.WriteHeader(http.StatusUnauthorized)
		ex.W.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"missing or invalid tariboy attribution token"}}`))
		return nil
	}
}

func (p *Proxy) Mint(a Attribution) (string, error) { return p.cfg.Tokens.Mint(a) }
func (p *Proxy) Revoke(token string) {
	attr, _ := p.cfg.Tokens.Resolve(token)
	if err := p.cfg.Tokens.Revoke(token); err != nil {
		p.cfg.Log.Error("revoke token: removal not persisted, token may return after restart",
			"agent", attr.Agent, "iteration", attr.Iteration, "err", err)
	}
}

// --- loop.ProxyBinder adapter ---

func (p *Proxy) ProxyBaseURL() string { return p.BaseURL() }

func (p *Proxy) ProxyBaseURLForToken(token string) string {
	return p.BaseURL() + "/_tariboy/" + url.PathEscape(token)
}

func (p *Proxy) MintToken(agent, iteration, imageName, imageTag, imageDigest string) (string, error) {
	return p.Mint(Attribution{Agent: agent, Iteration: iteration,
		ImageName: imageName, ImageTag: imageTag, ImageDigest: imageDigest})
}

func (p *Proxy) RevokeToken(token string) { p.Revoke(token) }

func (p *Proxy) RegisterProviderRoutes(token string, routes map[string]ProviderRoute) error {
	return p.cfg.Tokens.RegisterProviderRoutes(token, routes)
}

func (p *Proxy) RevokeIteration(iteration string) {
	if err := p.cfg.Tokens.RevokeIteration(iteration); err != nil {
		p.cfg.Log.Error("revoke iteration tokens: removal not persisted, tokens may return after restart",
			"iteration", iteration, "err", err)
	}
}

// UpdateTask stamps native task/root attribution onto the live token(s) matching
// key (a token string or iteration id) and returns how many were updated. Empty
// taskID/epicID clear the tags. See TokenRegistry.UpdateTask.
func (p *Proxy) UpdateTask(key, taskID, epicID string) int {
	return p.cfg.Tokens.UpdateTask(key, taskID, epicID)
}

func (p *Proxy) SetTaskIfEmpty(key, taskID, epicID string) (int, bool) {
	return p.cfg.Tokens.SetTaskIfEmpty(key, taskID, epicID)
}

// Listen binds a random loopback port and records the chosen address.
func (p *Proxy) Listen() (string, error) {
	return p.ListenAt("")
}

// ListenAt binds addr, which must resolve to a loopback IP. An empty address
// allocates a random IPv4 loopback port.
func (p *Proxy) ListenAt(addr string) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid AI proxy listen address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("AI proxy listen address must be loopback: %q", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	p.ln = ln
	// HTTP/1.1 plus HTTP/2 with prior knowledge (h2c) on the loopback
	// listener. No Read/WriteTimeout: model responses stream for minutes.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	p.server = &http.Server{
		Handler:           p,
		Protocols:         protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	return ln.Addr().String(), nil
}

func (p *Proxy) Serve() error {
	err := p.server.Serve(p.ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (p *Proxy) Shutdown(ctx context.Context) error {
	if p.server == nil {
		return nil
	}
	return p.server.Shutdown(ctx)
}

// CloseListener releases a listener that was bound but never served, for
// example when persisting its restart handoff address fails.
func (p *Proxy) CloseListener() error {
	if p.ln == nil {
		return nil
	}
	return p.ln.Close()
}

func (p *Proxy) Addr() string {
	if p.ln == nil {
		return ""
	}
	return p.ln.Addr().String()
}

func (p *Proxy) BaseURL() string { return "http://" + p.Addr() }

// doForward proxies to the resolved upstream and parses usage/model/cost.
// Provider credentials are forwarded as the harness sent them.
func (p *Proxy) doForward(ex *Exchange) error {
	if rejectForwardAuth(ex) {
		return nil
	}
	outReq := newForwardRequest(ex, p.upstreamFor(ex))
	if outReq == nil {
		return nil
	}

	client := sameOriginRedirectClient(p.cfg.Client)
	resp, err := client.Do(outReq)
	if err != nil {
		ex.Status = ex.failureStatus()
		ex.W.Header().Set("Content-Type", "application/json")
		ex.W.WriteHeader(http.StatusBadGateway)
		ex.W.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"upstream unreachable"}}`))
		return nil
	}
	defer resp.Body.Close()
	ex.UpstreamStatus = resp.StatusCode

	copyHeaders(ex.W.Header(), resp.Header)
	ex.W.WriteHeader(resp.StatusCode)

	p.relayForwardBody(ex, resp)
	if resp.StatusCode >= 400 || ex.Status != "" || ex.R.Context().Err() != nil {
		ex.Status = ex.failureStatus()
	} else {
		ex.Status = "ok"
	}
	return nil
}

// rejectForwardAuth answers a request that must not reach any upstream and
// reports whether it did.
func rejectForwardAuth(ex *Exchange) bool {
	if ex.Route != nil && headerContainsToken(ex.R.Header, ex.Token) {
		ex.Status = "auth_error"
		ex.W.WriteHeader(http.StatusUnauthorized)
		return true
	}
	if ex.Route == nil && Provider(ex.Provider).spec().requireAuthorization && ex.R.Header.Get("Authorization") == "" {
		ex.Status = "auth_error"
		ex.W.Header().Set("Content-Type", "application/json")
		ex.W.WriteHeader(http.StatusUnauthorized)
		ex.W.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"missing upstream authorization"}}`))
		return true
	}
	return false
}

// newForwardRequest builds the request for up. On a failure it answers the
// client itself and returns nil, and nothing may be sent upstream.
func newForwardRequest(ex *Exchange, up Upstream) *http.Request {
	target, err := url.Parse(strings.TrimRight(up.BaseURL, "/") + ex.Path)
	if err != nil {
		ex.Status = "upstream_error"
		ex.W.WriteHeader(http.StatusBadGateway)
		return nil
	}
	target.RawQuery = ex.R.URL.RawQuery

	outReq, err := http.NewRequestWithContext(ex.R.Context(), ex.R.Method, target.String(), forwardRequestBody(ex))
	if err != nil {
		ex.Status = "upstream_error"
		ex.W.WriteHeader(http.StatusBadGateway)
		return nil
	}
	copyHeaders(outReq.Header, ex.R.Header)
	outReq.Host = target.Host
	if Provider(ex.Provider).spec().passthrough && ex.R.ContentLength > 0 {
		outReq.ContentLength = ex.R.ContentLength
	}
	// Drop the client's Accept-Encoding so Go's transport negotiates gzip and
	// decompresses it; usage parsing and transcripts need the plain body.
	outReq.Header.Del("Accept-Encoding")
	if requestUsesAttributionToken(ex.R.Header, ex.Token) {
		// Codex authenticates to the custom provider with the iteration token.
		// That token grants attribution only and must never escape to the real
		// upstream; replace it with the daemon-owned provider credential.
		key := os.Getenv(up.KeyEnv)
		if key == "" {
			ex.Status = "upstream_error"
			ex.W.Header().Set("Content-Type", "application/json")
			ex.W.WriteHeader(http.StatusBadGateway)
			ex.W.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"upstream credential unavailable"}}`))
			return nil
		}
		outReq.Header.Del("x-api-key")
		outReq.Header.Set("Authorization", "Bearer "+key)
	}
	return outReq
}

// forwardRequestBody is the client's stream for a passthrough provider and the
// buffered request otherwise.
func forwardRequestBody(ex *Exchange) io.Reader {
	forwardBody := ex.ReqBody
	if ex.Route != nil && ex.Provider == string(ProviderOpenAI) && (ex.Path == "/chat/completions" || ex.Path == "/v1/chat/completions") {
		forwardBody = includeStreamUsage(forwardBody)
	}
	reqBody := io.Reader(bytes.NewReader(forwardBody))
	if Provider(ex.Provider).spec().passthrough {
		reqBody = ex.R.Body
	}
	return reqBody
}

// relayForwardBody copies the upstream body to the client and records usage.
// A failure while copying sets ex.Status.
func (p *Proxy) relayForwardBody(ex *Exchange, resp *http.Response) {
	if Provider(ex.Provider).spec().passthrough {
		ex.Streamed = true
		if err := copyFlush(ex.W, resp.Body); err != nil {
			ex.Status = "upstream_error"
		}
	} else if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		ex.Streamed = true
		if err := p.streamThrough(ex, resp.Body); err != nil {
			ex.Status = "upstream_error"
		}
	} else {
		body, rerr := io.ReadAll(resp.Body)
		// Pass through whatever bytes we received (byte-identical); a read error
		// mid-body means a truncated upstream response, which we surface as an
		// upstream error while still forwarding the partial body.
		ex.RespBody = body
		ex.W.Write(body)
		if rerr != nil {
			ex.Status = "upstream_error"
		} else {
			p.parseUsage(ex, body)
		}
	}
}

func headerContainsToken(h http.Header, token string) bool {
	if token == "" {
		return false
	}
	for _, values := range h {
		for _, value := range values {
			if strings.Contains(value, token) {
				return true
			}
		}
	}
	return false
}

// failureStatus names a failed exchange. A client that went away first (the
// session stopped mid-request) is not an upstream fault, and a 429 is a rate
// limit unless it answers the harness's startup quota probe.
func (ex *Exchange) failureStatus() string {
	switch {
	case ex.R.Context().Err() != nil:
		return "client_closed"
	case ex.UpstreamStatus == http.StatusTooManyRequests && isQuotaProbe(ex.ReqBody):
		return "quota_probe"
	case ex.UpstreamStatus == http.StatusTooManyRequests:
		return "rate_limited"
	}
	return "upstream_error"
}

// isQuotaProbe matches the request Claude Code sends at startup to read its
// quota: max_tokens 1 and one user message "quota". The upstream answers it
// with 429 even when the account is not limited.
func isQuotaProbe(body []byte) bool {
	var req struct {
		MaxTokens int `json:"max_tokens"`
		Messages  []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil || req.MaxTokens != 1 || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
		return false
	}
	var text string
	if json.Unmarshal(req.Messages[0].Content, &text) != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(req.Messages[0].Content, &blocks) != nil || len(blocks) != 1 {
			return false
		}
		text = blocks[0].Text
	}
	return text == "quota"
}

func isChatGPTRequest(h http.Header) bool {
	for _, accountID := range h.Values("chatgpt-account-id") {
		if accountID != "" {
			return true
		}
	}
	return false
}

func (p *Proxy) upstreamFor(ex *Exchange) Upstream {
	if ex.Route != nil {
		return Upstream{BaseURL: ex.Route.BaseURL}
	}
	provider := Provider(ex.Provider)
	if provider == ProviderOpenAI && isChatGPTRequest(ex.R.Header) {
		return p.cfg.Router.ResolveDefault(providerChatGPT)
	}
	if provider.spec().passthrough {
		return p.cfg.Router.ResolveDefault(string(provider))
	}
	return p.cfg.Router.Resolve(string(provider), modelFromBody(ex.ReqBody))
}

func includeStreamUsage(body []byte) []byte {
	var request map[string]json.RawMessage
	if json.Unmarshal(body, &request) != nil || string(request["stream"]) != "true" {
		return body
	}
	var options map[string]json.RawMessage
	if len(request["stream_options"]) != 0 && json.Unmarshal(request["stream_options"], &options) != nil {
		return body
	}
	if options == nil {
		options = make(map[string]json.RawMessage)
	}
	options["include_usage"] = json.RawMessage("true")
	request["stream_options"], _ = json.Marshal(options)
	updated, err := json.Marshal(request)
	if err != nil {
		return body
	}
	return updated
}

var errCrossOriginRedirect = errors.New("cross-origin redirect blocked")

func sameOriginRedirectClient(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	previous := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 &&
			(req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host) {
			return errCrossOriginRedirect
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &c
}

func requestUsesAttributionToken(h http.Header, token string) bool {
	if token == "" {
		return false
	}
	for _, key := range []string{"x-api-key", "Authorization"} {
		for _, value := range h.Values(key) {
			if value == token || value == "Bearer "+token {
				return true
			}
		}
	}
	return false
}

// respBodyCap bounds the copy of a streamed response body kept for the
// transcript. The client stream is never capped — only this tapped copy is.
const respBodyCap = 8 << 20 // 8 MiB

// streamThrough copies an SSE body to the client byte-for-byte (preserving the
// exact event:/data:/blank-line framing) while tapping data: payloads into the
// accumulator. ReadBytes keeps the delimiter, so the concatenation of every
// chunk written equals the upstream stream exactly (spec §9 streaming usage).
//
// It also TEEs the raw upstream bytes into a capped buffer so persist can record
// the streamed response (spec §9 gap). The tee is a copy: the client output is
// unchanged and stays byte-identical to the upstream stream even after the cap
// is hit — only the captured copy stops growing (a truncation marker is added).
func (p *Proxy) streamThrough(ex *Exchange, body io.Reader) error {
	acc := &SSEAccumulator{}
	flusher, _ := ex.W.(http.Flusher)
	br := bufio.NewReaderSize(body, 64*1024)
	var capture bytes.Buffer
	truncated := false
	var streamErr error
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			// Pass through unmodified so the client stream is byte-identical.
			_, writeErr := ex.W.Write(line)
			if writeErr == nil && flusher != nil {
				flusher.Flush()
			}
			// Tee a capped copy for the transcript (never touches client output).
			if room := respBodyCap - capture.Len(); room > 0 {
				if len(line) <= room {
					capture.Write(line)
				} else {
					capture.Write(line[:room])
					truncated = true
				}
			} else {
				truncated = true
			}
			// Tap usage from `data:` lines (space optional; ignore [DONE]).
			trimmed := bytes.TrimRight(line, "\r\n")
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				payload := bytes.TrimSpace(trimmed[len("data:"):])
				if len(payload) > 0 && !bytes.Equal(payload, []byte("[DONE]")) {
					acc.FeedData(payload)
				}
			}
			if writeErr != nil {
				streamErr = writeErr
				break
			}
		}
		if err != nil {
			if err != io.EOF {
				streamErr = err
			}
			break
		}
	}
	if truncated {
		capture.WriteString("\n[transcript truncated at cap]\n")
	}
	ex.RespBody = capture.Bytes()
	ex.Usage, ex.Model = acc.Result()
	if ex.Model == "" {
		ex.Model = modelFromBody(ex.ReqBody)
	}
	p.setUsageCost(ex)
	return streamErr
}

func copyFlush(dst http.ResponseWriter, src io.Reader) error {
	buf := make([]byte, 32<<10)
	flusher, _ := dst.(http.Flusher)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (p *Proxy) parseUsage(ex *Exchange, body []byte) {
	parse := Provider(ex.Provider).spec().parseUsage
	if parse == nil {
		return
	}
	u, model, ok := parse(body)
	if !ok {
		u, model, ok = ParseSSEUsage(body)
	}
	if ok {
		ex.Usage, ex.Model = u, model
		if ex.Model == "" {
			ex.Model = modelFromBody(ex.ReqBody)
		}
		p.setUsageCost(ex)
	}
}

func (p *Proxy) setUsageCost(ex *Exchange) {
	cost, known := p.cfg.Pricing.Price(ex.Model, ex.Usage)
	ex.CostUSD = cost
	if !known {
		p.cfg.Log.Warn("unknown model pricing", "model", boundedModel(ex.Model))
	}
}

const maxModelDiagnosticBytes = 256

func boundedModel(model string) string {
	if len(model) <= maxModelDiagnosticBytes {
		return model
	}
	return model[:maxModelDiagnosticBytes]
}

func modelFromBody(body []byte) string {
	var r struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &r) // the model is advisory; empty (GET /v1/models) and non-JSON bodies are normal
	return r.Model
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		// Skip hop-by-hop headers.
		switch k {
		case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
			"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Host", "Content-Length":
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

// anthropicErrorBody is the Anthropic Messages API error envelope. Field
// order matches the wire layout clients already see.
type anthropicErrorBody struct {
	Type  string               `json:"type"`
	Error anthropicErrorDetail `json:"error"`
}

type anthropicErrorDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func anthropicError(errType, message string) anthropicErrorBody {
	return anthropicErrorBody{Type: "error", Error: anthropicErrorDetail{Type: errType, Message: message}}
}

// connectError is the Connect protocol error JSON read by the cursor agent CLI.
type connectError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// marshalJSON encodes v without HTML escaping so ordinary values keep the
// byte layout of the former hand-written bodies.
func marshalJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return []byte(`{}`)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// writeJSONError writes v as a JSON error response with status.
func writeJSONError(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(marshalJSON(v))
}
