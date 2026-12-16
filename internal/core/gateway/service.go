package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// DefaultServiceTimeout bounds a service call through the end of the body.
const DefaultServiceTimeout = 30 * time.Second

// CallService invokes a service declared by an active module and decodes its result.
func (g *Gateway) CallService(ctx context.Context, module, name string, in, out any) error {
	return g.callService(ctx, serviceCaller{name: "core"}, module, name, in, out, false)
}

// CallBundledService binds a private core call to one verified process.
func (g *Gateway) CallBundledService(ctx context.Context, module, name string, in, out any) error {
	return g.callService(ctx, serviceCaller{name: "core", bundledOnly: true}, module, name, in, out, false)
}

// CallModuleService invokes a shared service for a module authenticated by the host.
func (g *Gateway) CallModuleService(ctx context.Context, caller, module, name string, in, out any) error {
	return g.callService(ctx, serviceCaller{name: "module:" + caller}, module, name, in, out, false)
}

// CallPublicService dispatches only public routes after the Module API verifies the exact grant.
func (g *Gateway) CallPublicService(ctx context.Context, caller, module, name string, in, out any) error {
	return g.callService(ctx, serviceCaller{name: "module:" + caller, publicOnly: true}, module, name, in, out, false)
}

type serviceCaller struct {
	name        string
	publicOnly  bool
	bundledOnly bool
}

// ReadStoreSetup resolves the catalog for initial setup under the worker's deadline.
func (g *Gateway) ReadStoreSetup(ctx context.Context) (storeproto.CatalogReadResult, error) {
	var out storeproto.CatalogReadResult
	err := g.callService(ctx, serviceCaller{name: "core"}, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &out, true)
	return out, err
}

// AddStoreSetup registers a Store under the setup worker's deadline.
func (g *Gateway) AddStoreSetup(ctx context.Context, req storeproto.CatalogAddRequest) (storeproto.Registration, error) {
	var out storeproto.Registration
	err := g.callService(ctx, serviceCaller{name: "core"}, "stores", storeproto.CatalogAddService, req, &out, true)
	return out, err
}

func (g *Gateway) callService(ctx context.Context, caller serviceCaller, module, name string, in, out any, workerDeadline bool) error {
	provider := g.serviceProvider(caller, module, name)
	if provider == nil || caller.bundledOnly && (!provider.manifest.TrustedService || provider.manifest.ServiceLife == nil) {
		return modproto.ModuleUnavailable(module)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode service request: %w", err)
	}
	if len(body) > modproto.MaxServiceRequestBody {
		return fmt.Errorf("service request exceeds %d bytes", modproto.MaxServiceRequestBody)
	}
	if !workerDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, g.ServiceTimeout)
		defer cancel()
	}
	var responseStarted atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotFirstResponseByte: func() { responseStarted.Store(true) },
	})
	target := "http://" + moduleHost + "/services/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	// A replayable body would let http.Transport retry on a stale connection.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	setServiceIdentity(req.Header, caller.name)

	var resp *http.Response
	current := func() bool { return g.currentService(provider) }
	if caller.publicOnly || caller.bundledOnly {
		backend, ok := g.backend.(publicBackend)
		if !ok {
			return modproto.ModuleUnavailable(module)
		}
		resp, err = backend.doPublic(module, req, current)
	} else {
		resp, err = g.backend.Do(module, req)
	}
	if err != nil {
		switch {
		case ctx.Err() == context.Canceled:
			return context.Canceled
		case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
			return modproto.ModuleUnavailable(module)
		case responseStarted.Load():
			return fmt.Errorf("invalid HTTP response from service %s/%s: %v", module, name, err)
		default:
			return modproto.ModuleUnavailable(module)
		}
	}
	err = readServiceResponse(ctx, resp, module, name, out)
	if caller.bundledOnly && !errors.Is(err, context.Canceled) && !current() {
		return modproto.ModuleUnavailable(module)
	}
	return err
}

func (g *Gateway) currentService(provider *module) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-provider.manifest.ServiceLife:
		return false
	default:
		return provider == g.active[provider.manifest.Name]
	}
}

// Check the selected life after resolving the handler or connecting the socket,
// before sending the request. The socket path may be reused across upgrades.
type publicBackend interface {
	doPublic(module string, r *http.Request, current func() bool) (*http.Response, error)
}

func (g *Gateway) serviceProvider(caller serviceCaller, module, name string) *module {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.active[module]
	if m != nil && slices.ContainsFunc(m.manifest.API.ServiceRoutes, func(r modproto.ServiceRoute) bool {
		if caller.publicOnly {
			return r.Name == name && r.Public
		}
		return r.Name == name && (caller.name == "core" || r.ModuleCallable)
	}) {
		return m
	}
	return nil
}

func readServiceResponse(ctx context.Context, resp *http.Response, module, name string, out any) error {
	// Closing the body also interrupts backends whose reads do not observe ctx.
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	defer closeBody()
	stopClose := context.AfterFunc(ctx, closeBody)
	defer stopClose()

	if resp.StatusCode < 200 || resp.StatusCode == http.StatusPartialContent || resp.StatusCode > 599 {
		return fmt.Errorf("invalid service response status %d", resp.StatusCode)
	}
	success := resp.StatusCode < 300
	limit := int64(modproto.MaxServiceErrorBody)
	if success {
		limit = modproto.MaxServiceResponseBody
	}
	raw, err := readServiceBody(ctx, resp, limit)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return modproto.ModuleUnavailable(module)
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case err != nil:
		return fmt.Errorf("service %s/%s: %v", module, name, err)
	case success:
		return modproto.DecodeServiceResult(raw, out)
	default:
		return modproto.DecodeServiceError(raw, resp.StatusCode)
	}
}

func readServiceBody(ctx context.Context, resp *http.Response, limit int64) ([]byte, error) {
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("service response exceeds %d bytes", limit)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("service response exceeds %d bytes", limit)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return raw, err
}
