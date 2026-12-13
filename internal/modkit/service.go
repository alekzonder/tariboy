package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/alekzonder/tariboy/internal/apischema"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Service is one typed module service. The embedded declaration goes
// into the manifest; Handler serves it on the module socket.
type Service struct {
	modproto.ServiceRoute
	Handler HookFunc
}

// ServiceOf declares a service with named struct request and result types. It
// derives both schemas and merges their components, refusing two different
// component schemas with the same name as a programming error at registration.
func ServiceOf[Req, Resp any](name, summary string, handler func(context.Context, Req) (Resp, error)) Service {
	request, requestSchemas := apischema.ResultSchemas(reflect.TypeFor[Req]())
	result, resultSchemas := apischema.ResultSchemas(reflect.TypeFor[Resp]())
	schemas := make(map[string]map[string]any, len(requestSchemas)+len(resultSchemas))
	merge := func(generated map[string]map[string]any) {
		for component, schema := range generated {
			if old, ok := schemas[component]; ok && !reflect.DeepEqual(old, schema) {
				panic(fmt.Sprintf("%s: component schema %s already declared differently", name, component))
			}
			schemas[component] = schema
		}
	}
	merge(requestSchemas)
	merge(resultSchemas)
	return Service{
		ServiceRoute: modproto.ServiceRoute{
			Name: name, Summary: summary, RequestSchema: request, ResultSchema: result, Schemas: schemas,
		},
		Handler: func(ctx context.Context, body json.RawMessage) (any, error) {
			var req Req
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: "invalid service body: " + err.Error()}
			}
			return handler(ctx, req)
		},
	}
}

func serviceHandler(h HookFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, modproto.MaxServiceRequestBody))
		if err != nil {
			WriteError(w, Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: "invalid service body: " + err.Error()})
			return
		}
		result, err := safely(func() (any, error) { return h(r.Context(), raw) })
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteOK(w, result)
	}
}

// CallService invokes a service shared by another module through the core.
func (c *Client) CallService(ctx context.Context, module, name string, in, out any) error {
	if !modproto.ValidModuleName(module) || !modproto.ValidDottedName(name) {
		return errors.New("invalid module or service name")
	}
	// Leave time to receive the gateway's own 30-second timeout as a typed error.
	return c.postRead(ctx, callTimeout+5*time.Second, "modules/"+module+"/services/"+name, in, out)
}
