package moduleapi

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	defaultEventLimit = 100
	maxEventLimit     = 500
	maxEventWaitS     = 25
)

// readEvents is GET events?after=&types=&limit=&wait_s=. Empty types means
// every type the manifest declared, never every type in the log.
func (a *API) readEvents(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Events == nil {
		unavailable(w, "events")
		return
	}
	q := r.URL.Query()
	after, ok := cursorParam(w, q.Get("after"))
	if !ok {
		return
	}
	limit, ok := intParam(w, q.Get("limit"), "limit", defaultEventLimit, 1, maxEventLimit)
	if !ok {
		return
	}
	waitS, ok := intParam(w, q.Get("wait_s"), "wait_s", 0, 0, maxEventWaitS)
	if !ok {
		return
	}
	types, ok := eventTypes(w, q.Get("types"), id)
	if !ok {
		return
	}
	events := []modproto.Event{}
	if len(types) > 0 {
		var err error
		events, err = a.cfg.Events.Read(r.Context(), after, types, limit, time.Duration(waitS)*time.Second)
		if errors.Is(err, modevents.ErrCursorExpired) {
			// first_seq lets a reader resume from the oldest kept event.
			var expired *modevents.ExpiredError
			var details map[string]any
			if errors.As(err, &expired) {
				details = map[string]any{"first_seq": expired.First}
			}
			api.WriteErrData(w, http.StatusGone, modproto.CodeCursorExpired, "the event cursor is outside the kept log", details)
			return
		}
		if err != nil {
			api.WriteError(w, a.cfg.Log, "module "+id.Name+" events", err)
			return
		}
	}
	api.WriteOK(w, modproto.EventsResponse{Events: events})
}

// eventTypes resolves the types query against the manifest: empty means all
// the declared types, a type outside them is answered 403.
func eventTypes(w http.ResponseWriter, raw string, id plugins.Identity) ([]string, bool) {
	var types []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t == "" {
			continue
		}
		if !slices.Contains(id.Events, t) {
			api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare event "+t)
			return nil, false
		}
		types = append(types, t)
	}
	if len(types) == 0 {
		return id.Events, true
	}
	return types, true
}

// cursorParam parses the optional after cursor; a bad value is answered 400.
func cursorParam(w http.ResponseWriter, raw string) (int64, bool) {
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "after must be a non-negative integer")
		return 0, false
	}
	return n, true
}

// intParam parses an optional integer query value within [lo, hi]; a bad
// value is answered 400 bad_request.
func intParam(w http.ResponseWriter, raw, name string, def, lo, hi int) (int, bool) {
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", name+" must be an integer from "+strconv.Itoa(lo)+" to "+strconv.Itoa(hi))
		return 0, false
	}
	return n, true
}
