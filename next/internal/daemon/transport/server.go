// Package transport serves operator RPCs and terminal streams.
package transport

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type Server struct {
	threads interface {
		Watch(context.Context, string, string, uint64) (core.ThreadBatch, error)
	}
	reg        *rpckit.Registry
	events     core.EventStream
	operations *operationkit.Manager
	terminal   terminal
	watches    map[string][]string
	access     Access
	attempts   attempts
	ctx        context.Context
	cancel     context.CancelFunc
	slots      chan struct{}
}

func New(r *core.Runtime, reg *rpckit.Registry, watches map[string][]string, access Access, operations *operationkit.Manager) (*Server, error) {
	if access.Kind == Legacy {
		if _, err := config.ReadToken(access.TokenFile); err != nil {
			return nil, err
		}
	}
	s := &Server{reg: reg, operations: operations, watches: watches, access: access, slots: make(chan struct{}, 64)}
	if !access.Recovery {
		s.threads, s.events, s.terminal = r.Threads, r.Events, r.Iterations
		if err := api.RegisterOperator(reg, "core.thread.watch", nil, s.threadWatch); err != nil {
			return nil, err
		}
		if err := api.RegisterOperator(reg, "daemon.watch", nil, s.watch); err != nil {
			return nil, err
		}
		if err := api.RegisterOperator(reg, "daemon.unwatch", nil, unwatch); err != nil {
			return nil, err
		}
	}
	if access.Kind == Public {
		for _, method := range reg.Methods() {
			if !sharedMethod(method.Name) {
				return nil, fmt.Errorf("unclassified public RPC %q", method.Name)
			}
		}
	}
	reg.SetRequestContext(s.requestContext)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

func (s *Server) Close() { s.cancel() }

func local(q *http.Request) bool {
	remote, _, err := net.SplitHostPort(q.RemoteAddr)
	if err != nil || !net.ParseIP(remote).IsLoopback() {
		return false
	}
	host, _, err := net.SplitHostPort(q.Host)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(q.Host, "["), "]")
	}
	if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		return false
	}
	origins := q.Header.Values("Origin")
	return len(origins) == 0 || len(origins) == 1 && strings.EqualFold(origins[0], "http://"+q.Host)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if !s.access.allowed(q) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if s.ctx.Err() != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if s.access.Kind == Admin && q.URL.Path == "/proof" {
		s.access.Proof.ServeHTTP(w, q)
		return
	}
	if s.access.Kind == Public && q.URL.Path == "/login" {
		if len(q.Header.Values("Authorization")) != 0 {
			s.reject(w, q, http.StatusUnauthorized)
			return
		}
		s.manage(w, q, nil)
		return
	}
	p, ok := s.access.authenticate(q, false)
	if !ok {
		s.reject(w, q, http.StatusUnauthorized)
		return
	}
	if q.URL.Path == "/auth" && (s.access.Kind == Public || s.access.Kind == Admin) {
		s.manage(w, q, &p)
		return
	}
	if s.access.Recovery && q.URL.Path != "/rpc" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	verify := func(touch bool) bool { _, valid := s.access.authenticate(q, touch); return valid }
	check := func() bool { return verify(false) }
	ctx := context.WithValue(q.Context(), credentialsKey{}, credentials{subject(p), verify})
	ctx, cancel := context.WithCancel(rpckit.WithAuthorization(ctx, check))
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if s.access.Kind == Public && q.Method == http.MethodGet {
		go expire(ctx, cancel, check)
	}
	switch q.URL.Path {
	case "/rpc":
		session := &session{ctx: ctx, active: make(map[string]context.CancelFunc)}
		s.reg.ServeHTTP(w, q.WithContext(context.WithValue(ctx, sessionKey{}, session)))
	case "/terminal":
		s.stream(w, q.WithContext(ctx), verify)
	default:
		http.NotFound(w, q)
	}
}

func expire(ctx context.Context, cancel context.CancelFunc, check func() bool) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !check() {
				cancel()
				return
			}
		}
	}
}

// Classify each built-in explicitly before exposing it on the public listener.
func sharedMethod(name string) bool {
	switch name {
	case "core.agent.activity", "core.agent.assign", "core.agent.create", "core.agent.get",
		"core.agent.list", "core.agent.remove", "core.agent.session.reset",
		"core.agent.start", "core.agent.stop", "core.agent.update",
		"core.harness.inspect", "core.harness.list", "core.image.build",
		"core.image.inspect", "core.image.list", "core.image.push", "core.image.pull", "core.iteration.cancel",
		"core.iteration.get", "core.iteration.history", "core.iteration.list",
		"core.iteration.logs", "core.iteration.output", "core.iteration.resize", "core.iteration.screen",
		"core.iteration.send", "core.iteration.send-keys", "core.iteration.start",
		"core.iteration.status", "core.mail.list", "core.mail.read",
		"core.mail.reply", "core.mail.send", "core.module.disable",
		"core.module.enable", "core.module.inspect", "core.module.install",
		"core.module.list", "core.module.logs", "core.module.preview",
		"core.module.restart", "core.module.uninstall", "core.thread.cancel",
		"core.thread.create", "core.thread.get", "core.thread.history",
		"core.thread.list", "core.thread.remove", "core.thread.respond",
		"core.thread.send", "core.thread.unload", "core.thread.update",
		"core.thread.watch", "core.transcript", "daemon.discover",
		"daemon.operation.cancel", "daemon.operation.cleanup", "daemon.operation.inspect",
		"daemon.operation.list", "daemon.operation.logs", "daemon.operation.preview",
		"daemon.operation.start", "daemon.reindex", "daemon.status",
		"daemon.unwatch", "daemon.usage", "daemon.watch":
		return true
	}
	return false
}
