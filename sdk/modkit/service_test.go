package modkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type serviceComponent struct {
	ID string `json:"id"`
}

type serviceRequest struct {
	Text   string           `json:"text"`
	Shared serviceComponent `json:"shared"`
}

type serviceResultComponent struct {
	OK bool `json:"ok"`
}

type serviceResponse struct {
	Text   string                 `json:"text"`
	Shared serviceComponent       `json:"shared"`
	Result serviceResultComponent `json:"result"`
}

func newEchoService() Service {
	return ServiceOf("demo.echo", "Echo a typed request", func(_ context.Context, req serviceRequest) (serviceResponse, error) {
		return serviceResponse{
			Text:   "echo:" + req.Text,
			Shared: req.Shared,
			Result: serviceResultComponent{OK: true},
		}, nil
	})
}

func TestServiceOfDerivesRequestAndResultSchemas(t *testing.T) {
	t.Parallel()
	svc := newEchoService()
	if svc.Name != "demo.echo" || svc.Summary != "Echo a typed request" {
		t.Fatalf("declaration = %+v", svc.ServiceRoute)
	}
	if got := svc.RequestSchema["$ref"]; got != "#/components/schemas/serviceRequest" {
		t.Fatalf("request $ref = %v", got)
	}
	if got := svc.ResultSchema["$ref"]; got != "#/components/schemas/serviceResponse" {
		t.Fatalf("result $ref = %v", got)
	}
	for _, name := range []string{"serviceRequest", "serviceResponse", "serviceComponent", "serviceResultComponent"} {
		if svc.Schemas[name] == nil {
			t.Errorf("merged schemas lack %s: %v", name, svc.Schemas)
		}
	}
	if len(svc.Schemas) != 4 {
		t.Fatalf("merged schemas = %v, want four components", svc.Schemas)
	}
}

func TestServiceTypedRoundTrip(t *testing.T) {
	t.Parallel()
	m := &Module{Services: []Service{newEchoService()}}
	rr := do(m.Handler(), http.MethodPost, "/services/demo.echo", `{"text":"hello","shared":{"id":"s-1"}}`, nil)
	e := decode(t, rr)
	var got serviceResponse
	if err := json.Unmarshal(e.Result, &got); err != nil {
		t.Fatal(err)
	}
	want := serviceResponse{Text: "echo:hello", Shared: serviceComponent{ID: "s-1"}, Result: serviceResultComponent{OK: true}}
	if rr.Code != http.StatusOK || !e.OK || !reflect.DeepEqual(got, want) {
		t.Fatalf("answer = %d %s, decoded result = %+v, want %+v", rr.Code, rr.Body, got, want)
	}
}

func TestServiceOfRejectsConflictingComponentNames(t *testing.T) {
	t.Parallel()
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(fmt.Sprint(r), "component schema StopRequest already declared differently") {
			t.Fatalf("panic = %v, want conflicting StopRequest component refusal", r)
		}
	}()
	ServiceOf("demo.collision", "Colliding schemas", func(context.Context, StopRequest) (modproto.StopRequest, error) {
		return modproto.StopRequest{}, nil
	})
}

type StopRequest struct {
	Different bool `json:"different"`
}

func TestServiceRejectsBadJSON(t *testing.T) {
	t.Parallel()
	svc := ServiceOf("demo.echo", "Echo", func(_ context.Context, req serviceRequest) (serviceResponse, error) {
		return serviceResponse{}, nil
	})
	rr := do((&Module{Services: []Service{svc}}).Handler(), http.MethodPost, "/services/demo.echo", `{`, nil)
	e := decode(t, rr)
	if rr.Code != http.StatusBadRequest || e.OK || e.Error == nil || e.Error.Code != "bad_request" ||
		!strings.HasPrefix(e.Error.Message, "invalid service body: ") {
		t.Fatalf("answer = %d %s, want 400 bad_request", rr.Code, rr.Body)
	}
}

func TestServiceHandlerErrorKeepsPublicFields(t *testing.T) {
	t.Parallel()
	svc := ServiceOf("demo.fail", "Fail", func(context.Context, serviceRequest) (serviceResponse, error) {
		return serviceResponse{}, Error{
			Status: http.StatusUnprocessableEntity,
			Code:   "invalid_snapshot",
			Msg:    "snapshot is incomplete",
			Data:   map[string]any{"missing": []string{"visits"}, "task": "T-1"},
		}
	})
	rr := do((&Module{Services: []Service{svc}}).Handler(), http.MethodPost, "/services/demo.fail", `{"text":"x","shared":{"id":"s"}}`, nil)
	e := decode(t, rr)
	wantDetails := map[string]any{"missing": []any{"visits"}, "task": "T-1"}
	if rr.Code != http.StatusUnprocessableEntity || e.OK || e.Error == nil ||
		e.Error.Code != "invalid_snapshot" || e.Error.Message != "snapshot is incomplete" ||
		!reflect.DeepEqual(e.Error.Details, wantDetails) {
		t.Fatalf("answer = %d %s", rr.Code, rr.Body)
	}
}

// Not parallel: modkit logs panics to the process default logger, which this
// test replaces for its duration; a parallel test would log into it meanwhile.
func TestServicePanicIsInternal(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	svc := ServiceOf("demo.panic", "Panic", func(context.Context, serviceRequest) (serviceResponse, error) {
		panic("service secret")
	})
	rr := do((&Module{Services: []Service{svc}}).Handler(), http.MethodPost, "/services/demo.panic", `{"text":"x","shared":{"id":"s"}}`, nil)
	e := decode(t, rr)
	if rr.Code != http.StatusInternalServerError || e.OK || e.Error == nil ||
		e.Error.Code != "internal" || e.Error.Message != "internal error" || strings.Contains(rr.Body.String(), "service secret") {
		t.Fatalf("answer = %d %s, want 500 internal without panic details", rr.Code, rr.Body)
	}
}

type serviceBodyRequest struct {
	Padding string `json:"padding"`
}

type serviceBodyResponse struct {
	OK bool `json:"ok"`
}

func TestServiceRequestBodyLimitIs16MiB(t *testing.T) {
	t.Parallel()
	const limit = 16 << 20
	calls := 0
	svc := ServiceOf("demo.body", "Body limit", func(_ context.Context, req serviceBodyRequest) (serviceBodyResponse, error) {
		calls++
		return serviceBodyResponse{OK: req.Padding != ""}, nil
	})
	h := (&Module{Services: []Service{svc}}).Handler()
	bodyAtLimit := func(size int) string {
		const prefix = `{"padding":"`
		const suffix = `"}`
		return prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
	}

	rr := do(h, http.MethodPost, "/services/demo.body", bodyAtLimit(limit), nil)
	if rr.Code != http.StatusOK || calls != 1 {
		t.Fatalf("16 MiB request = %d %s, handler calls = %d", rr.Code, rr.Body, calls)
	}
	rr = do(h, http.MethodPost, "/services/demo.body", bodyAtLimit(limit+1), nil)
	e := decode(t, rr)
	if rr.Code != http.StatusBadRequest || e.Error == nil || e.Error.Code != "bad_request" || calls != 1 {
		t.Fatalf("over-limit request = %d %s, handler calls = %d", rr.Code, rr.Body, calls)
	}
}
