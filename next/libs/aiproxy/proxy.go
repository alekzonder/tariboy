// Package aiproxy provides an optional, loopback-only model gateway.
package aiproxy

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
)

type Config struct {
	Observe         Observer                                 `json:"-" yaml:"-"`
	RecoverListener func(token string) (net.Listener, error) `json:"-" yaml:"-"`
	VerifyPeer      func(token, peer, addr string) bool      `json:"-" yaml:"-"`
	// AutoPricing estimates model costs when neither explicit rate is set.
	// RefreshPrices permits the daily public catalog download in that mode.
	AutoPricing, RefreshPrices bool
	ActiveThread               func(thread, run string) (bool, error) `json:"-" yaml:"-"`
	TranscriptBodies           bool
	TranscriptDir              string
	// Active checks retained leases before the listener starts.
	Active func(agent, iteration string) (bool, error) `json:"-" yaml:"-"`

	Listen                                                          string
	OpenAIURL, AnthropicURL, OpenAIKey, AnthropicKey                string
	InputPerMillion, OutputPerMillion, AgentBudget, IterationBudget float64
}

type Usage struct {
	Requests         int64   `json:"requests"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	UnpricedRequests int64   `json:"unpriced_requests,omitempty"`
}

type Proxy struct {
	listener     *net.TCPListener
	cfg          Config
	db           *proxyDB
	server       *http.Server
	busy         sync.Map
	audit        sync.Mutex
	inflight     map[string]int
	auditFailed  map[Owner]bool
	slots        chan struct{}
	socketSlots  chan struct{}
	sockets      sync.WaitGroup
	stopped      chan struct{}
	failed       atomic.Bool
	cancel       context.CancelFunc
	prices       atomic.Pointer[priceTable]
	priceRefresh sync.WaitGroup
}

func provider(raw, host string) (string, error) {
	if raw == "" {
		return "https://" + host + "/v1", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("invalid provider URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return "", errors.New("provider requires HTTPS or loopback")
	}
	return strings.TrimSuffix(strings.TrimRight(raw, "/"), "/v1") + "/v1", nil
}

func Open(base string, cfg Config) (*Proxy, error) {
	if !filepath.IsAbs(base) {
		return nil, errors.New("proxy requires absolute state directory")
	}
	for _, n := range []float64{cfg.InputPerMillion, cfg.OutputPerMillion, cfg.AgentBudget, cfg.IterationBudget} {
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errors.New("invalid proxy rate or budget")
		}
	}
	var err error
	if cfg.OpenAIURL, err = provider(cfg.OpenAIURL, "api.openai.com"); err != nil {
		return nil, err
	}
	if cfg.AnthropicURL, err = provider(cfg.AnthropicURL, "api.anthropic.com"); err != nil {
		return nil, err
	}
	db, err := database(base)
	if err != nil {
		return nil, err
	}
	if cfg.TranscriptDir == "" {
		cfg.TranscriptDir = base
	}
	if !filepath.IsAbs(cfg.TranscriptDir) {
		db.Close()
		return nil, errors.New("absolute transcript directory required")
	}
	if err := reconcile(db, cfg); err != nil {
		db.Close()
		return nil, err
	}
	cfg.Active, cfg.ActiveThread = nil, nil
	ln, err := listen(db, cfg.Listen, cfg.RecoverListener)
	if err != nil {
		db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Proxy{listener: ln.(*net.TCPListener), inflight: make(map[string]int), auditFailed: make(map[Owner]bool), db: db, cfg: cfg, cancel: cancel, slots: make(chan struct{}, 16), socketSlots: make(chan struct{}, 128), stopped: make(chan struct{})}
	if cfg.AutoPricing && cfg.InputPerMillion == 0 && cfg.OutputPerMillion == 0 {
		p.startPricing(ctx, filepath.Join(base, "litellm.json"), http.DefaultTransport)
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	p.server = &http.Server{Protocols: protocols,
		Addr: ln.Addr().String(), Handler: http.HandlerFunc(p.handle),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: time.Minute, IdleTimeout: time.Minute,
		ErrorLog:    log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		defer close(p.stopped)
		p.server.Serve(ln)
	}()
	return p, nil
}

func reconcile(db *proxyDB, cfg Config) error {
	rows, err := db.From("leases").Prepared(true).
		LeftJoin(goqu.T("runs"), goqu.Using("token")).
		Select("agent", "iteration", "leases.rowid", goqu.COALESCE(goqu.C("run"), goqu.C("iteration"))).
		Executor().Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	var expired []int64
	for rows.Next() {
		var agent, iteration, run string
		var id int64
		if err := rows.Scan(&agent, &iteration, &id, &run); err != nil {
			return err
		}
		ok := false
		if agent == "" {
			if cfg.ActiveThread != nil {
				ok, err = cfg.ActiveThread(iteration, run)
			}
		} else if cfg.Active != nil {
			ok, err = cfg.Active(agent, iteration)
		} else {
			ok = true
		}
		if err != nil {
			return err
		}
		if !ok {
			expired = append(expired, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range expired {
		if _, err := db.Delete("leases").Prepared(true).Where(goqu.Ex{"rowid": id}).Executor().Exec(); err != nil {
			return err
		}
	}
	return nil
}

func listen(db *proxyDB, addr string, recover func(string) (net.Listener, error)) (net.Listener, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("proxy requires a loopback listener")
	}
	var saved string
	var active bool
	address := db.From("listener").Select("addr").Where(goqu.Ex{"id": 1})
	state := db.Select(goqu.COALESCE(address, ""), goqu.L("EXISTS ?", db.From("leases")))
	if err := db.scan(context.Background(), state, &saved, &active); err != nil {
		return nil, err
	}
	if port == "0" && saved != "" {
		if h, _, err := net.SplitHostPort(saved); err == nil && h == host {
			addr = saved
		}
	}
	if active && saved != addr {
		return nil, errors.New("cannot move active proxy listener")
	}
	if active && recover != nil {
		return recoverListener(db, addr, recover)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	_, err = db.Insert("listener").Prepared(true).Rows(goqu.Record{"id": 1, "addr": ln.Addr().String()}).
		OnConflict(goqu.DoUpdate("id", goqu.Record{"addr": goqu.I("excluded.addr")})).Executor().Exec()
	if err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (p *Proxy) Prepare(ctx context.Context, agent, iteration, harness string) (map[string]string, error) {
	return p.PrepareOwner(ctx, Owner{Agent: agent, Iteration: iteration}, iteration)
}

type Owner struct {
	Agent     string `json:"agent,omitempty"`
	Iteration string `json:"iteration,omitempty"`
	Thread    string `json:"thread,omitempty"`
}

var ErrInvalidOwner = errors.New("invalid proxy owner")

func (o Owner) Valid() bool {
	component := func(s string) bool {
		return filepath.IsLocal(s) && s != "." && filepath.Base(s) == s && !strings.ContainsAny(s, "\\\x00")
	}
	if o.Thread != "" {
		return o.Agent == "" && o.Iteration == "" && component(o.Thread)
	}
	return component(o.Agent) && component(o.Iteration)
}

// Only threads have an empty agent key. Their second key is the stable thread ID.
func (o Owner) key() string { return o.Iteration + o.Thread }

func (o Owner) filter() goqu.Ex {
	return goqu.Ex{"agent": o.Agent, "iteration": o.key()}
}

func (db *proxyDB) leaseRun() exp.SQLFunctionExpression {
	run := db.From("runs").Select("run").Where(goqu.I("runs.token").Eq(goqu.I("leases.token")))
	return goqu.COALESCE(run, goqu.C("iteration"))
}

func (p *Proxy) PrepareOwner(ctx context.Context, o Owner, run string) (map[string]string, error) {
	base, err := p.lease(ctx, o, run, "", false)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"TARIBOY_PROXY_URL": base + "/v1",
		"OPENAI_BASE_URL":   base + "/v1", "OPENAI_API_KEY": "sk-local",
		"ANTHROPIC_BASE_URL": base, "ANTHROPIC_API_KEY": "sk-local",
	}, nil
}

func (p *Proxy) lease(ctx context.Context, o Owner, run, routes string, public bool) (string, error) {
	if !o.Valid() || run == "" {
		return "", ErrInvalidOwner
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	_, err = tx.Delete("leases").Prepared(true).Where(o.filter(), p.db.leaseRun().Neq(run)).Executor().ExecContext(ctx)
	if err != nil {
		return "", err
	}
	var lease struct {
		Token  string
		Routes string
	}
	found, err := tx.From("leases").Prepared(true).Select("token", goqu.COALESCE(goqu.C("routes"), "").As("routes")).Where(o.filter()).ScanStructContext(ctx, &lease)
	if err != nil {
		return "", err
	}
	token := lease.Token
	if found && lease.Routes != routes {
		return "", errors.New("proxy routes changed for active run")
	}
	if !found {
		token = rand.Text()
		if public {
			token = "p_" + token
		}
		if _, err = tx.Insert("leases").Prepared(true).Rows(goqu.Record{
			"agent": o.Agent, "iteration": o.key(), "token": token, "routes": goqu.L("NULLIF(?, '')", routes),
		}).Executor().ExecContext(ctx); err != nil {
			return "", err
		}
	}
	_, err = tx.Insert("runs").Prepared(true).Rows(goqu.Record{"token": token, "run": run}).
		OnConflict(goqu.DoUpdate("token", goqu.Record{"run": goqu.I("excluded.run")})).Executor().ExecContext(ctx)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return "http://" + p.server.Addr + "/" + token, nil
}

func (p *Proxy) Finished(agent, iteration string) {
	p.FinishOwner(Owner{Agent: agent, Iteration: iteration}, iteration)
}

func (p *Proxy) FinishOwner(o Owner, run string) {
	if !o.Valid() || run == "" {
		return
	}
	p.audit.Lock()
	defer p.audit.Unlock()
	result, err := p.db.Delete("leases").Prepared(true).Where(o.filter(), p.db.leaseRun().Eq(run)).Executor().Exec()
	if err != nil {
		p.failed.Store(true)
		return
	}
	if n, _ := result.RowsAffected(); n > 0 && p.compress(o) != nil {
		p.auditFailed[o] = true
	}
}

func (p *Proxy) UsageOwner(ctx context.Context, o Owner) (Usage, error) {
	if !o.Valid() {
		return Usage{}, ErrInvalidOwner
	}
	return p.usage(ctx, o.Agent, o.key(), o.Thread != "")
}

func (p *Proxy) Usage(ctx context.Context, agent, iteration string) (Usage, error) {
	return p.usage(ctx, agent, iteration, false)
}

func (p *Proxy) usage(ctx context.Context, agent, iteration string, thread bool) (Usage, error) {
	q := p.db.From("usage")
	if thread || agent != "" {
		q = q.Where(goqu.Ex{"agent": agent})
	} else {
		q = q.Where(goqu.C("agent").Neq(""))
	}
	if iteration != "" {
		q = q.Where(goqu.Ex{"iteration": iteration})
	}
	return p.totalUsage(ctx, q)
}

// UsageIterations reads an agent thread's original counters without charging another owner.
func (p *Proxy) UsageIterations(ctx context.Context, agent string, ids []string) (Usage, error) {
	if agent == "" {
		return Usage{}, ErrInvalidOwner
	}
	if len(ids) == 0 {
		return Usage{}, nil
	}
	// Keep the number of SQLite parameters constant for long-lived threads.
	data, err := json.Marshal(ids)
	if err != nil {
		return Usage{}, err
	}
	q := p.db.From("usage").Where(goqu.Ex{"agent": agent}, goqu.L("iteration IN (SELECT value FROM json_each(?))", string(data)))
	return p.totalUsage(ctx, q)
}

func (p *Proxy) totalUsage(ctx context.Context, q *goqu.SelectDataset) (Usage, error) {
	var u Usage
	q = q.Select(
		goqu.COALESCE(goqu.SUM("requests"), 0), goqu.COALESCE(goqu.SUM("input"), 0),
		goqu.COALESCE(goqu.SUM("output"), 0), goqu.COALESCE(goqu.SUM("nanos"), 0),
		goqu.COALESCE(goqu.SUM("cache_read"), 0), goqu.COALESCE(goqu.SUM("cache_write"), 0),
		goqu.COALESCE(goqu.SUM("unpriced"), 0),
	)
	err := p.db.scan(ctx, q, &u.Requests, &u.InputTokens, &u.OutputTokens, &u.CostUSD,
		&u.CacheReadTokens, &u.CacheWriteTokens, &u.UnpricedRequests)
	u.CostUSD /= 1e9
	return u, err
}

func (p *Proxy) Close() error {
	// Stop socket registration before waiting for hijacked HTTP connections.
	p.audit.Lock()
	p.cancel()
	p.audit.Unlock()
	p.priceRefresh.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	if err != nil {
		p.server.Close()
	}
	<-p.stopped
	p.sockets.Wait()
	return errors.Join(err, p.db.Close())
}

// RemoveAgent excludes transcript writers and reindexing during file removal.
func (p *Proxy) RemoveAgent(ctx context.Context, name string, removeFiles func() error) error {
	if name == "" {
		return ErrInvalidOwner
	}
	p.audit.Lock()
	defer p.audit.Unlock()
	if p.inflight[name] > 0 {
		return errors.New("agent still has active proxy requests")
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"leases", "usage", "ai_requests", "audit_heads"} {
		if _, err := tx.Delete(table).Prepared(true).Where(goqu.Ex{"agent": name}).Executor().ExecContext(ctx); err != nil {
			return err
		}
	}
	if err := removeFiles(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for o := range p.auditFailed {
		if o.Agent == name {
			delete(p.auditFailed, o)
		}
	}
	return nil
}

// RemoveOfflineAgent handles an existing database while proxying is disabled.
func RemoveOfflineAgent(ctx context.Context, base, name string, removeFiles func() error) error {
	if _, err := os.Lstat(filepath.Join(base, "proxy.db")); errors.Is(err, os.ErrNotExist) {
		return removeFiles()
	} else if err != nil {
		return err
	}
	db, err := database(base)
	if err != nil {
		return err
	}
	defer db.Close()
	return (&Proxy{db: db}).RemoveAgent(ctx, name, removeFiles)
}
