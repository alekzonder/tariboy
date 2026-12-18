// Package aiproxy provides an optional, loopback-only model gateway.
package aiproxy

import (
	"context"
	"crypto/rand"
	"database/sql"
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

	_ "modernc.org/sqlite"
)

type Config struct {
	ActiveThread     func(thread, run string) (bool, error) `json:"-" yaml:"-"`
	TranscriptBodies bool
	TranscriptDir    string
	// Active checks retained leases before the listener starts.
	Active func(agent, iteration string) (bool, error) `json:"-" yaml:"-"`

	Listen                                                          string
	OpenAIURL, AnthropicURL, OpenAIKey, AnthropicKey                string
	InputPerMillion, OutputPerMillion, AgentBudget, IterationBudget float64
}

type Usage struct {
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

type Proxy struct {
	cfg         Config
	db          *sql.DB
	server      *http.Server
	busy        sync.Map
	audit       sync.Mutex
	inflight    map[string]int
	auditFailed map[Owner]bool
	slots       chan struct{}
	stopped     chan struct{}
	failed      atomic.Bool
	cancel      context.CancelFunc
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
	ln, err := listen(db, cfg.Listen)
	if err != nil {
		db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Proxy{inflight: make(map[string]int), auditFailed: make(map[Owner]bool), db: db, cfg: cfg, cancel: cancel, slots: make(chan struct{}, 16), stopped: make(chan struct{})}
	p.server = &http.Server{
		Addr: ln.Addr().String(), Handler: http.HandlerFunc(p.serve),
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

func database(base string) (*sql.DB, error) {
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(base); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("proxy needs a private directory")
	}
	path := filepath.Join(base, "proxy.db")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		err = f.Close()
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("proxy needs a private database")
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS listener(id INTEGER PRIMARY KEY, addr TEXT);
 CREATE TABLE IF NOT EXISTS leases(agent TEXT, iteration TEXT, token TEXT UNIQUE, PRIMARY KEY(agent, iteration));
 CREATE TABLE IF NOT EXISTS runs(token TEXT PRIMARY KEY, run TEXT);
 CREATE TRIGGER IF NOT EXISTS revoke AFTER DELETE ON leases BEGIN DELETE FROM runs WHERE token=OLD.token; END;
 CREATE TABLE IF NOT EXISTS ai_requests(agent TEXT, iteration TEXT, id INTEGER, metadata BLOB, PRIMARY KEY(agent, iteration,id));
 CREATE TABLE IF NOT EXISTS audit_heads(agent TEXT, iteration TEXT, last INTEGER, PRIMARY KEY(agent, iteration));
 CREATE TRIGGER IF NOT EXISTS advance_head AFTER INSERT ON ai_requests BEGIN
   INSERT INTO audit_heads VALUES(NEW.agent, NEW.iteration, NEW.id)
   ON CONFLICT(agent,iteration) DO UPDATE SET last=MAX(last,excluded.last);
 END;
 INSERT OR IGNORE INTO audit_heads SELECT agent,iteration,MAX(id) FROM ai_requests GROUP BY agent,iteration;
 CREATE TABLE IF NOT EXISTS usage(agent TEXT, iteration TEXT, requests INTEGER, input INTEGER, output INTEGER, nanos INTEGER, PRIMARY KEY(agent, iteration));`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func reconcile(db *sql.DB, cfg Config) error {
	rows, err := db.Query("SELECT agent,iteration,leases.rowid,COALESCE(run,iteration) FROM leases LEFT JOIN runs USING(token)")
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
		if _, err := db.Exec("DELETE FROM leases WHERE rowid=?", id); err != nil {
			return err
		}
	}
	return nil
}

func listen(db *sql.DB, addr string) (net.Listener, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("proxy requires a loopback listener")
	}
	var saved string
	var active bool
	if err := db.QueryRow("SELECT COALESCE((SELECT addr FROM listener WHERE id=1),''), EXISTS(SELECT 1 FROM leases)").Scan(&saved, &active); err != nil {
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
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("INSERT OR REPLACE INTO listener VALUES(1,?)", ln.Addr().String()); err != nil {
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

func (p *Proxy) PrepareOwner(ctx context.Context, o Owner, run string) (map[string]string, error) {
	if !o.Valid() || run == "" {
		return nil, ErrInvalidOwner
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec("DELETE FROM leases WHERE agent=? AND iteration=? AND COALESCE((SELECT run FROM runs WHERE runs.token=leases.token),iteration)<>?", o.Agent, o.key(), run)
	if err != nil {
		return nil, err
	}
	var token string
	err = tx.QueryRow("INSERT INTO leases VALUES(?,?,?) ON CONFLICT(agent,iteration) DO UPDATE SET token=token RETURNING token", o.Agent, o.key(), rand.Text()).Scan(&token)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO runs VALUES(?,?)", token, run); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	base := "http://" + p.server.Addr + "/" + token
	return map[string]string{
		"TARIBOY_PROXY_URL": base + "/v1",
		"OPENAI_BASE_URL":   base + "/v1", "OPENAI_API_KEY": "sk-local",
		"ANTHROPIC_BASE_URL": base, "ANTHROPIC_API_KEY": "sk-local",
	}, nil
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
	result, err := p.db.Exec("DELETE FROM leases WHERE agent=? AND iteration=? AND COALESCE((SELECT run FROM runs WHERE runs.token=leases.token),iteration)=?", o.Agent, o.key(), run)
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
	var u Usage
	err := p.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(requests),0),COALESCE(SUM(input),0),COALESCE(SUM(output),0),COALESCE(SUM(nanos),0)/1e9 FROM usage WHERE (agent='')=? AND (?='' OR agent=?) AND (?='' OR iteration=?)`, thread, agent, agent, iteration, iteration).Scan(&u.Requests, &u.InputTokens, &u.OutputTokens, &u.CostUSD)
	return u, err
}

func (p *Proxy) Close() error {
	p.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	if err != nil {
		p.server.Close()
	}
	<-p.stopped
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
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE agent=?", name); err != nil {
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
