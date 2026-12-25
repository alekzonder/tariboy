package transport

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const browserProtocol = "tariboy.v1"
const ticketLifetime = 30 * time.Second

type ticketBinding struct {
	host, origin, path, id, run string
	certificate                 [32]byte
}

func (a Access) binding(q *http.Request, path, id, run string) ticketBinding {
	b := ticketBinding{host: q.Host, origin: q.Header.Get("Origin"), path: path, id: id, run: run}
	if a.Kind == Public {
		b.certificate = sha256.Sum256(q.TLS.PeerCertificates[0].Raw)
	}
	return b
}

type ticket struct {
	binding       ticketBinding
	authorization string
	expires       time.Time
	cleanup       *time.Timer
}

// A store belongs to exactly one listener.
type tickets struct {
	attempts attempts
	mu       sync.Mutex
	pending  map[string]ticket
}

func (t *tickets) issue(q *http.Request, b ticketBinding) string {
	if !t.attempts.allow(q.RemoteAddr) {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) >= 1024 {
		return ""
	}
	if t.pending == nil {
		t.pending = make(map[string]ticket)
	}
	var random [32]byte
	rand.Read(random[:])
	key := base64.RawURLEncoding.EncodeToString(random[:])
	// Forget the bearer on expiry even when the listener goes idle.
	expires := time.Now().Add(ticketLifetime)
	cleanup := time.AfterFunc(ticketLifetime, func() { t.mu.Lock(); delete(t.pending, key); t.mu.Unlock() })
	t.pending[key] = ticket{b, q.Header.Get("Authorization"), expires, cleanup}
	return key
}

func (s *Server) issueTicket(w http.ResponseWriter, q *http.Request) {
	if q.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if q.Header.Get("Origin") == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var request struct {
		Target string          `json:"target"`
		ID     json.RawMessage `json:"id"`
		RunID  json.RawMessage `json:"run_id"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, q.Body, 4096))
	d.DisallowUnknownFields()
	var id, run string
	if q.URL.RawQuery != "" || d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF ||
		request.RunID != nil && (json.Unmarshal(request.RunID, &run) != nil || run == "") ||
		!(request.Target == "rpc" && request.ID == nil && run == "" || request.Target == "terminal" && json.Unmarshal(request.ID, &id) == nil && terminalTarget(id, run)) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := s.tickets.issue(q, s.access.binding(q, "/"+request.Target, id, run))
	if key == "" {
		s.reject(w, q, http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"ticket": key, "expires_in": int(ticketLifetime.Seconds())})
}

// Redeem before the ordinary authentication path so it rechecks the original
// bearer and the current TLS chain for the entire socket lifetime.
func (s *Server) redeem(q *http.Request) (*http.Request, bool) {
	var key string
	protocols := strings.Split(strings.Join(q.Header.Values("Sec-WebSocket-Protocol"), ","), ",")
	version := false
	for _, p := range protocols {
		p = strings.TrimSpace(p)
		if p == browserProtocol {
			version = true
		}
		if value, ok := strings.CutPrefix(p, "ticket."); ok {
			if value == "" {
				return nil, false
			}
			key = value
		}
	}
	if key == "" {
		return q, true
	}
	if !version || len(protocols) != 2 || len(q.Header.Values("Authorization")) != 0 ||
		q.Method != http.MethodGet || !strings.EqualFold(q.Header.Get("Upgrade"), "websocket") {
		return nil, false
	}
	t := &s.tickets
	t.mu.Lock()
	v, ok := t.pending[key]
	delete(t.pending, key)
	t.mu.Unlock()
	if !ok {
		return nil, false
	}
	v.cleanup.Stop()
	if !v.expires.After(time.Now()) || v.binding != s.access.binding(q, q.URL.Path, q.URL.Query().Get("id"), q.URL.Query().Get("run_id")) {
		return nil, false
	}
	q = q.Clone(q.Context())
	q.Header.Set("Sec-WebSocket-Protocol", browserProtocol)
	q.Header.Set("Authorization", v.authorization)
	return q, true
}
