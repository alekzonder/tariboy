// Package transport serves operator RPCs and terminal streams.
package transport

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/core"
	"github.com/alekzonder/tariboy/libs/rpckit"
)

type Server struct {
	reg       *rpckit.Registry
	events    core.EventStream
	terminal  terminal
	watches   map[string][]string
	tokenFile string
	ctx       context.Context
	cancel    context.CancelFunc
	slots     chan struct{}
}

func New(r *core.Runtime, reg *rpckit.Registry, watches map[string][]string, tokenFile string) (*Server, error) {
	if tokenFile != "" {
		if _, err := ReadToken(tokenFile); err != nil {
			return nil, err
		}
	}
	s := &Server{reg: reg, events: r.Events, terminal: r.Iterations, watches: watches, tokenFile: tokenFile, slots: make(chan struct{}, 64)}
	if err := rpckit.Register(reg, "daemon.watch", s.watch); err != nil {
		return nil, err
	}
	if err := rpckit.Register(reg, "daemon.unwatch", unwatch); err != nil {
		return nil, err
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

func (s *Server) Close() { s.cancel() }

// ReadToken validates the file at each use, including after atomic replacement.
func ReadToken(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&077 != 0 {
		return "", errors.New("token requires a private regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if len(b) > 4096 || v == "" || strings.IndexFunc(v, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("invalid token file")
	}
	return v, nil
}

func local(q *http.Request, unix bool) bool {
	if unix {
		addr, _ := q.Context().Value(http.LocalAddrContextKey).(*net.UnixAddr)
		return addr != nil && len(q.Header.Values("Origin")) == 0
	}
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
	if !local(q, s.tokenFile == "") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	header := q.Header.Get("Authorization")
	check := func() bool {
		if s.tokenFile == "" {
			return true
		}
		token, err := ReadToken(s.tokenFile)
		return err == nil && subtle.ConstantTimeCompare([]byte(header), []byte("Bearer "+token)) == 1
	}
	if !check() {
		w.WriteHeader(http.StatusUnauthorized)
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
	ctx, cancel := context.WithCancel(rpckit.WithAuthorization(q.Context(), check))
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	switch q.URL.Path {
	case "/rpc":
		session := &session{ctx: ctx, active: make(map[string]context.CancelFunc)}
		s.reg.ServeHTTP(w, q.WithContext(context.WithValue(ctx, sessionKey{}, session)))
	case "/terminal":
		s.stream(w, q.WithContext(ctx), check)
	default:
		http.NotFound(w, q)
	}
}
