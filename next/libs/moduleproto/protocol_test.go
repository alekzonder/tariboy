package moduleproto

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestHandshake(t *testing.T) {
	m := Manifest{Name: "sample", Version: "1", Protocol: 1}
	h := Handshake{Name: "sample", Version: "1", Protocol: 1, Token: "fresh"}
	if err := h.Validate(m, "fresh"); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Handshake){
		func(h *Handshake) { h.Name = "other" },
		func(h *Handshake) { h.Version = "2" },
		func(h *Handshake) { h.Protocol++ },
		func(h *Handshake) { h.Token = "stale" },
	} {
		bad := h
		mutate(&bad)
		if err := bad.Validate(m, "fresh"); err == nil || strings.Contains(err.Error(), bad.Token) {
			t.Errorf("failed rejection or leaked token")
		}
	}
	m.Commands = []Binding{{Operation: &OperationSchema{}}}
	if h.Validate(m, "fresh") == nil {
		t.Fatal("missing operation support")
	}
	h.Token = ""
	if h.Validate(m, "") == nil {
		t.Fatal("empty token accepted")
	}
}

func TestServe(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "module-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := dir + "/s"
	t.Setenv(SocketEnv, socket)
	t.Setenv(TokenEnv, "fresh")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var host, module rpckit.Registry
	if err := rpckit.Register(&host, "other.text.count", func(ctx context.Context, in Event) (string, error) { return in.ID, nil }); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&module, EventMethod, func(ctx context.Context, in Event) (Ack, error) {
		var ack Ack
		var client Client = rpckit.PeerFromContext(ctx)
		err := client.Call(ctx, "other.text.count", in, &ack.ID)
		return ack, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterOperations(&module); err != nil {
		t.Fatal(err)
	}
	connected := make(chan *rpckit.Peer, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if HandshakeFromRequest(r).Validate(Manifest{Commands: []Binding{{Operation: &OperationSchema{}}}, Name: "sample", Version: "1", Protocol: 1}, "fresh") != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p, err := rpckit.Accept(w, r, &host)
		if err != nil {
			t.Error(err)
			return
		}
		connected <- p
		<-p.Done()
	})}
	go server.Serve(l)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := Serve(ctx, "sample", "2", &module); err == nil {
		t.Fatal("wrong version connected")
	}
	done := make(chan error, 1)
	started := make(chan string, 1)
	stopped := make(chan struct{})
	go func() {
		done <- ServeWithClient(ctx, "sample", "1", &module, func(live context.Context, c Client) {
			defer close(stopped)
			var out string
			if err := c.Call(live, "other.text.count", Event{ID: "connected"}, &out); err != nil {
				t.Error(err)
			}
			started <- out
			<-live.Done()
		})
	}()
	select {
	case p := <-connected:
		defer p.Close()
		event := Event{ID: "first", Name: "core.agent.created", Data: json.RawMessage(`{}`)}
		if err := Deliver(ctx, p, event); err != nil {
			t.Fatal(err)
		}
		if err := Deliver(ctx, p, Event{ID: "boundary", Reset: true}); err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-started:
			if result != "connected" {
				t.Fatal(result)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		p.Close()
	case err := <-done:
		t.Fatalf("serve exited: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-done:
		select {
		case <-stopped:
		default:
			t.Fatal("background callback survived disconnect")
		}
	case <-time.After(time.Second):
		t.Fatal("serve leaked")
	}
}

func TestWrongAcknowledgment(t *testing.T) {
	var r rpckit.Registry
	if err := rpckit.Register(&r, EventMethod, func(_ context.Context, in Event) (Ack, error) {
		if in.ID == "new" {
			return Ack{ID: "old"}, nil
		}
		return Ack{ID: in.ID}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, event := range []Event{{Reset: true}, {ID: "new", Reset: true}, {ID: "other"}} {
		if Deliver(t.Context(), &r, event) == nil {
			t.Fatal("accepted invalid delivery")
		}
	}
}
