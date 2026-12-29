package transport

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/google/uuid"
)

type Listener int

const (
	Unix Listener = iota + 1
	Legacy
	Local
	Public
	Admin
)

type Access struct {
	Settings       *Settings
	InstallationID string
	AllowedOrigins []string
	Kind           Listener
	Store          *authkit.Store
	TokenFile      string
	Proof          http.Handler
	Recovery       bool
	Logger         *slog.Logger
}

func (a Access) allowed(q *http.Request) bool {
	origins := q.Header.Values("Origin")
	switch a.Kind {
	case Unix:
		addr, _ := q.Context().Value(http.LocalAddrContextKey).(*net.UnixAddr)
		return addr != nil && len(origins) == 0
	case Public:
		return liveChain(q) && a.origin(q)
	case Admin:
		addr, _ := q.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		return addr != nil && q.Host == addr.String() && len(origins) == 0 && local(q)
	case Legacy, Local:
		return local(q) && a.origin(q)
	}
	return false
}

func liveChain(q *http.Request) bool {
	if q.TLS == nil || len(q.TLS.PeerCertificates) == 0 {
		return false
	}
	now := time.Now()
	for _, chain := range q.TLS.VerifiedChains {
		valid := len(chain) > 0
		for _, cert := range chain {
			if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

type credentials struct {
	id     string
	verify func(bool) bool
}
type credentialsKey struct{}

func newRequestID() string { return "req_" + uuid.NewString() }

// Watch refreshes inherit the connection context without the request session.
func (s *Server) requestContext(ctx context.Context, method string) (context.Context, func(error)) {
	c, _ := ctx.Value(credentialsKey{}).(credentials)
	if s.access.Kind == Public && ctx.Value(sessionKey{}) != nil && c.verify != nil {
		ctx = api.WithActivity(ctx, c.verify)
	}
	if s.access.Kind != Admin && !s.access.Recovery && c.verify != nil {
		ctx = api.WithIdentity(ctx, s.access.InstallationID, c.id)
	}
	requestID := newRequestID()
	ctx = logkit.WithIDs(ctx, requestID, 0)
	ctx, finish := s.traceRPC(ctx, method, requestID)
	if s.access.Logger != nil {
		s.access.Logger.InfoContext(ctx, "RPC request", "component", "rpc", "subject", c.id)
	}
	return ctx, finish
}

func (a Access) authenticate(q *http.Request, touch bool) (authkit.Principal, bool) {
	headers := q.Header.Values("Authorization")
	if a.Kind == Unix || a.Kind == Local {
		return authkit.Principal{ID: "local"}, true
	}
	if len(headers) != 1 {
		return authkit.Principal{}, false
	}
	token, ok := strings.CutPrefix(headers[0], "Bearer ")
	if !ok || token == "" {
		return authkit.Principal{}, false
	}
	switch a.Kind {
	case Public:
		if !liveChain(q) {
			return authkit.Principal{}, false
		}
		p, err := a.Store.Check(q.TLS.PeerCertificates[0], token, touch)
		return p, err == nil
	case Admin:
		return authkit.Principal{Root: true}, a.Store.Root(token)
	case Legacy:
		want, err := config.ReadToken(a.TokenFile)
		return authkit.Principal{ID: "legacy"}, err == nil && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
	}
	return authkit.Principal{}, false
}

type attempts struct {
	mu     sync.Mutex
	until  time.Time
	counts map[string]int
}

func (a *attempts) allow(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	return a.take(host, 30)
}

func (a *attempts) take(host string, limit int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Now().After(a.until) {
		a.until = time.Now().Add(time.Minute)
		a.counts = make(map[string]int)
	}
	if a.counts[host] >= limit || len(a.counts) >= 4096 && a.counts[host] == 0 {
		return false
	}
	a.counts[host]++
	return true
}

func (s *Server) manage(w http.ResponseWriter, q *http.Request, caller *authkit.Principal) {
	login := caller == nil
	if q.Method != http.MethodPost || q.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var r authkit.Request
	d := json.NewDecoder(http.MaxBytesReader(w, q.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if login {
		r.Action = "login"
	}
	if s.access.Kind == Public && (login || r.Action == "password.change") && !s.attempts.allow(q.RemoteAddr) {
		s.reject(w, q, http.StatusTooManyRequests)
		return
	}
	var value any
	var err error
	var p authkit.Principal
	if login {
		var token string
		token, err = s.access.Store.Login(q.TLS.PeerCertificates[0], r.User, r.Password)
		if err == nil {
			p, err = s.access.Store.Check(q.TLS.PeerCertificates[0], token, false)
		}
		value = map[string]string{"token": token}
	} else {
		p = *caller
		if s.access.Recovery && r.Action != "ca.show" && r.Action != "ca.rotate" && r.Action != "server.renew" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		value, err = s.access.Store.Do(p, r)
		if err == nil && !p.Root {
			// Logout and revocation may intentionally invalidate this same credential.
			if _, ok := s.access.authenticate(q, true); !ok && !revokes(r.Action) {
				err = authkit.ErrDenied
			}
		}
	}
	s.audit(q.Context(), p, r, value, err)
	switch {
	case errors.Is(err, authkit.ErrLimited):
		w.WriteHeader(http.StatusTooManyRequests)
	case err != nil && login:
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, authkit.ErrDenied):
		w.WriteHeader(http.StatusForbidden)
	case err != nil:
		w.WriteHeader(http.StatusBadRequest)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(value)
	}
}

func subject(p authkit.Principal) string {
	if p.Root {
		return "root"
	}
	return p.ID
}

func (s *Server) audit(ctx context.Context, p authkit.Principal, r authkit.Request, value any, err error) {
	if s.access.Logger == nil {
		return
	}
	// Only successful store actions have validated names and target IDs.
	action, object := "rejected", ""
	if err == nil {
		action = r.Action
		if result, ok := value.(map[string]string); ok {
			object = result["id"]
		}
		switch action {
		case "cert.revoke", "session.revoke", "token.revoke":
			object = r.ID
		}
	} else if r.Action == "login" {
		action = "login"
	}
	s.access.Logger.InfoContext(logkit.WithIDs(ctx, newRequestID(), 0), "authentication", "action", action, "subject", subject(p), "object", object, "success", err == nil)
}

func revokes(action string) bool {
	switch action {
	case "logout", "password.change", "cert.revoke", "session.revoke", "token.revoke":
		return true
	}
	return false
}

func (s *Server) reject(w http.ResponseWriter, q *http.Request, status int) {
	if logger := s.access.Logger; logger != nil {
		action := "bearer"
		if status == http.StatusTooManyRequests {
			action = "limited"
		}
		logger.InfoContext(logkit.WithIDs(q.Context(), newRequestID(), 0), "authentication", "action", action, "success", false)
	}
	w.WriteHeader(status)
}
