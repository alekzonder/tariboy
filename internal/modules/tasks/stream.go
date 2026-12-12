package tasksmodule

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/coder/websocket"
)

// streamRoute is the path of the task event stream, a stream raw route.
const streamRoute = "/api/tasks/ws"

const (
	// replayPage is how many event hints one Replay call returns at most.
	replayPage = 200
	// pingEvery is the keepalive interval of an idle stream.
	pingEvery = 25 * time.Second
	// pingTimeout bounds the wait for the answer to one ping.
	pingTimeout = 5 * time.Second
)

// serveStream is the task event stream of the operator UI, the handler the
// daemon served as GET /api/tasks/ws: it sends the hints of the events after
// the after query parameter in pages, a reset hint first when events past the
// cursor are gone, then follows the event source until either side ends.
func (m *Module) serveStream(w http.ResponseWriter, r *http.Request) {
	if m.cfg.Events == nil {
		modkit.WriteError(w, errUnavailable)
		return
	}
	actor, err := streamActor(r)
	if err != nil {
		modkit.WriteError(w, err)
		return
	}
	// The core has checked the token and refused an untrusted browser Origin
	// before it proxied the request, and the gateway sends it to the module's
	// host, which no browser page has as its Origin: the origin check of the
	// websocket library would refuse every browser.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := ws.CloseRead(r.Context())
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	wake, cancel := m.cfg.Events.Subscribe()
	defer cancel()
	s := &stream{ws: ws, events: m.cfg.Events, actor: actor, after: after}
	if err := s.send(ctx); err != nil {
		return
	}
	s.follow(ctx, wake)
}

// streamActor is the customer of the principal the gateway sets on an
// operator raw route.
func streamActor(r *http.Request) (tasks.Actor, error) {
	_, principal, _, _ := modkit.Identity(r)
	login, ok := strings.CutPrefix(principal, "user:")
	if !ok || login == "" {
		return tasks.Actor{}, errUnknownPrincipal
	}
	return tasks.CustomerActor(login), nil
}

// stream is one open event stream and its cursor.
type stream struct {
	ws     *websocket.Conn
	events tasks.EventSource
	actor  tasks.Actor
	after  int64
}

// send writes the hints after the cursor, page by page, and moves the cursor.
func (s *stream) send(ctx context.Context) error {
	for {
		hints, reset, err := s.events.Replay(ctx, s.actor, s.after, replayPage)
		if err != nil {
			return err
		}
		if reset {
			if err := s.write(ctx, tasks.EventHint{Type: "reset", Sequence: s.after}); err != nil {
				return err
			}
		}
		for _, hint := range hints {
			if err := s.write(ctx, hint); err != nil {
				return err
			}
			s.after = hint.Sequence
		}
		if len(hints) < replayPage {
			return nil
		}
	}
}

func (s *stream) write(ctx context.Context, hint tasks.EventHint) error {
	raw, _ := json.Marshal(hint)
	return s.ws.Write(ctx, websocket.MessageText, raw)
}

// follow sends the new hints on every wake and pings the idle client until
// the client goes away, the source closes the subscription, or a write or
// ping fails.
func (s *stream) follow(ctx context.Context, wake <-chan struct{}) {
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok || s.send(ctx) != nil {
				return
			}
		case <-ping.C:
			pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := s.ws.Ping(pingCtx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
