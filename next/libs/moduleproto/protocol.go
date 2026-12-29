package moduleproto

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// MailboxUnavailable means a mail recipient does not exist. Replaying a
// creation event for a retired agent cannot deliver to that address.
const MailboxUnavailable = -32004

const (
	SocketEnv   = "TARIBOY_MODULE_SOCKET"
	TokenEnv    = "TARIBOY_MODULE_TOKEN"
	EventMethod = "event"
)

type Client interface {
	Call(ctx context.Context, method string, params, result any) error
	Notify(ctx context.Context, method string, params any) error
}

// Caller is set by the host, never by the sender's parameters.
type Caller struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Instance  string `json:"instance,omitempty"`
	Iteration string `json:"iteration,omitempty"`
}

// Invocation wraps service parameters for providers requesting caller_context.
type Invocation struct {
	Caller Caller          `json:"caller"`
	Params json.RawMessage `json:"params"`
}

// AgentSnapshot exposes scheduling state and live grants without the agent configuration.
type AgentSnapshot struct {
	Name         string   `json:"name"`
	Instance     string   `json:"instance"`
	Running      bool     `json:"running"`
	Active       bool     `json:"active"`
	LatestID     string   `json:"latest_id"`
	LatestStatus string   `json:"latest_status"`
	Capabilities []string `json:"capabilities"`
}

type Handshake struct {
	Contract   bool
	Operations bool
	Name       string
	Version    string
	Protocol   int
	Token      string `json:"-"`
}

func HandshakeFromRequest(r *http.Request) Handshake {
	h := r.Header
	token, ok := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	if !ok {
		return Handshake{}
	}
	protocol, err := strconv.Atoi(h.Get("X-Module-Protocol"))
	if err != nil {
		return Handshake{}
	}
	return Handshake{
		Contract:   h.Get("X-Module-Contract") == "1",
		Operations: h.Get("X-Module-Operations") == "1",
		Name:       h.Get("X-Module-Name"), Version: h.Get("X-Module-Version"),
		Protocol: protocol, Token: token,
	}
}

// Validate authenticates an upgrade against a validated manifest and this launch's token.
func (h Handshake) Validate(m Manifest, token string) error {
	if token == "" || subtle.ConstantTimeCompare([]byte(h.Token), []byte(token)) != 1 ||
		h.Name != m.Name || h.Version != m.Version || h.Protocol != Protocol || m.Protocol != Protocol {
		return errors.New("module handshake rejected")
	}
	for _, binding := range m.Commands {
		if binding.Operation != nil && !h.Operations {
			return errors.New("module does not support operations")
		}
	}
	return nil
}

// Serve connects to the private host socket and serves until cancellation or disconnect.
func Serve(ctx context.Context, name, version string, registry *rpckit.Registry) error {
	return ServeWithClient(ctx, name, version, registry, nil)
}

// ServeWithClient runs background work for the life of the connection.
// The callback must return on cancellation. ServeWithClient waits for it.
func ServeWithClient(ctx context.Context, name, version string, registry *rpckit.Registry, run func(context.Context, Client)) error {
	socket, token := os.Getenv(SocketEnv), os.Getenv(TokenEnv)
	if !filepath.IsAbs(socket) || token == "" || !ValidName(name) || !filename.MatchString(version) || registry == nil {
		return errors.New("invalid module configuration")
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	headers.Set("X-Module-Name", name)
	headers.Set("X-Module-Version", version)
	headers.Set("X-Module-Protocol", strconv.Itoa(Protocol))
	for _, method := range registry.Methods() {
		if method.Name == ContractMethod {
			headers.Set("X-Module-Contract", "1")
		}
		if method.Name == OperationMethod {
			headers.Set("X-Module-Operations", "1")
			ctx = rpckit.WithLongCall(ctx, OperationMethod)
		}
	}
	dialCtx, telemetry := providerObserver(ctx)
	peer, err := rpckit.Dial(dialCtx, "ws://local/", rpckit.UnixClient(socket), headers, registry)
	if err != nil {
		return err
	}
	defer peer.Close()
	if telemetry != nil {
		go forwardTelemetry(ctx, peer, telemetry)
	}
	if run != nil {
		live, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			run(live, peer)
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-peer.Done():
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("module connection closed")
	}
}

// Event carries a stable delivery ID, including for a reset to a new journal boundary.
type Event struct {
	ID    string          `json:"id"`
	Name  string          `json:"name,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Reset bool            `json:"reset,omitempty"`
}

type Ack struct {
	ID string `json:"id"`
}

// Deliver succeeds only when the recipient acknowledges this event.
func Deliver(ctx context.Context, client Client, event Event) error {
	if event.ID == "" || (!event.Reset && event.Name == "") {
		return errors.New("missing event ID or name")
	}
	var ack Ack
	if err := client.Call(ctx, EventMethod, event, &ack); err != nil {
		return err
	}
	if ack.ID != event.ID {
		return errors.New("event acknowledgment mismatch")
	}
	return nil
}
