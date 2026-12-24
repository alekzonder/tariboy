package transport

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
)

type streamProvider struct {
	*core.Services
	mode   string
	buffer *rpckit.Buffer[json.RawMessage]
}

func (p streamProvider) Contracts() map[string]moduleproto.Contract {
	return map[string]moduleproto.Contract{"sample": {Version: "2.0.0", Methods: []rpckit.Method{{
		Name: "sample.log.read", Params: json.RawMessage(`{"type":"object"}`), Result: json.RawMessage(`{"type":"boolean"}`),
		Stream: &rpckit.Stream{Mode: p.mode, EventSchema: json.RawMessage(`{"type":"string"}`)},
	}}}}
}

func (p streamProvider) StreamSource(method string, params json.RawMessage) (string, rpckit.Source[json.RawMessage]) {
	if method != "sample.log.read" || string(params) != `{"name":"log"}` {
		return "", nil
	}
	return p.mode, func(ctx context.Context, c rpckit.Cursor) (rpckit.Page[json.RawMessage], error) {
		if rpckit.APIVersion(ctx) != "2.0.0" {
			return rpckit.Page[json.RawMessage]{}, context.Canceled
		}
		return p.buffer.Read(ctx, c)
	}
}

func TestStreamResume(t *testing.T) {
	for _, mode := range []string{"buffered", "live", "persistent"} {
		t.Run(mode, func(t *testing.T) {
			b := rpckit.NewBuffer[json.RawMessage]("a", 2)
			b.Publish(json.RawMessage(`"first"`))
			r := new(rpckit.Registry)
			writes := make(chan bool, 2)
			check(t, rpckit.Register(r, "core.thread.send", func(ctx context.Context, _ struct{}) (bool, error) {
				_ = rpckit.PeerFromContext(ctx).Close()
				writes <- true
				return true, nil
			}))
			s, url, _ := serve(t, r, nil)
			s.services = streamProvider{mode: mode, buffer: b}
			c, err := sdk.New("http"+strings.TrimPrefix(url, "ws"), sdk.Options{Bearer: "valid"})
			check(t, err)
			defer c.Close()
			batches := make(chan rpckit.Batch[string], 10)
			ends := make(chan sdk.StreamEnd, 3)
			ctx := rpckit.WithAPIVersion(t.Context(), "2.0.0")
			start := func(pos rpckit.Cursor) func() error {
				stop, err := sdk.Stream(ctx, c, "sample.log.read", map[string]string{"name": "log"}, pos, func(batch rpckit.Batch[string]) { batches <- batch }, func(end sdk.StreamEnd) { ends <- end })
				check(t, err)
				return stop
			}
			stop := start(rpckit.Cursor{})
			first := await(t, batches)
			if first.Seq != 1 || (len(first.Events) == 0) != (mode == "live") || first.Gap {
				t.Fatal(first)
			}
			if c.Call(sdk.WithWebSocket(rpckit.WithAPIVersion(ctx, "1.5.0")), "core.thread.send", struct{}{}, nil) == nil {
				t.Fatal("missing disconnect")
			}
			await(t, writes)
			b.Publish(json.RawMessage(`"second"`))
			check(t, c.Reconnect(ctx))
			next := await(t, batches)
			if len(writes) != 0 || next.Seq != 2 || (len(next.Events) == 0) != (mode == "live") || next.Gap {
				t.Fatal(next)
			}
			check(t, stop())
			check(t, stop())
			if end := await(t, ends); end.Reason != "unsubscribe" {
				t.Fatal(end)
			}
			if mode == "live" {
				return
			}
			b.Publish(json.RawMessage(`"third"`))
			for _, cursor := range []rpckit.Cursor{{Generation: "a"}, {Generation: "old", After: 3}} {
				stop = start(cursor)
				if got := await(t, batches); !got.Gap || got.Generation != "a" || got.Seq != 3 || strings.Join(got.Events, ",") != "second,third" {
					t.Fatal(got)
				}
				check(t, stop())
				await(t, ends)
			}
		})
	}
}

type streamThread struct{}

func (streamThread) Watch(_ context.Context, id, run string, after uint64) (core.ThreadBatch, error) {
	if id == "missing" {
		return core.ThreadBatch{}, sql.ErrNoRows
	}
	return core.ThreadBatch{RunID: "new", Seq: 1, Gap: run != "new", Events: []harnesskit.Event{{Kind: "user", Seq: 1}}}, nil
}

func TestThreadStreamIsolation(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	s.threads = streamThread{}
	c, err := sdk.New("http"+strings.TrimPrefix(url, "ws"), sdk.Options{Bearer: "valid"})
	check(t, err)
	defer c.Close()
	ctx := rpckit.WithAPIVersion(t.Context(), "1.5.0")
	batches := make(chan rpckit.Batch[harnesskit.Event], 3)
	ends := make(chan sdk.StreamEnd, 3)
	start := func(id string) func() error {
		stop, err := sdk.Stream(ctx, c, "core.thread.watch", map[string]string{"id": id}, rpckit.Cursor{Generation: "old", After: 9007199254740993}, func(b rpckit.Batch[harnesskit.Event]) { batches <- b }, func(e sdk.StreamEnd) { ends <- e })
		check(t, err)
		return stop
	}
	stop := start("ok")
	got := await(t, batches)
	if !got.Gap || got.Generation != "new" || got.Events[0].Kind != "user" {
		t.Fatal(got)
	}
	retired := start("missing")
	if e := await(t, ends); e.Reason != "error" || e.Error == nil {
		t.Fatal(e)
	}
	check(t, retired())
	check(t, stop())
	if e := await(t, ends); e.Reason != "unsubscribe" {
		t.Fatal(e)
	}
}

func TestStreamAccountClose(t *testing.T) {
	b := rpckit.NewBuffer[json.RawMessage]("a", 2)
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	s.services = streamProvider{mode: "buffered", buffer: b}
	c, err := sdk.New("http"+strings.TrimPrefix(url, "ws"), sdk.Options{Bearer: "valid"})
	check(t, err)
	defer c.Close()
	ends := make(chan sdk.StreamEnd, 2)
	ctx := rpckit.WithAPIVersion(t.Context(), "2.0.0")
	stop, err := sdk.Stream(ctx, c, "sample.log.read", map[string]string{"name": "log"}, rpckit.Cursor{}, func(rpckit.Batch[string]) {}, func(e sdk.StreamEnd) { ends <- e })
	check(t, err)
	check(t, c.Close())
	if end := await(t, ends); end.Reason != "unsubscribe" {
		t.Fatal(end)
	}
	check(t, stop())
	if len(ends) != 0 {
		t.Fatal("stream ended twice")
	}
}

func TestThreadStreamDisconnect(t *testing.T) {
	r := new(rpckit.Registry)
	check(t, rpckit.Register(r, "core.thread.send", func(ctx context.Context, _ struct{}) (bool, error) {
		return false, rpckit.PeerFromContext(ctx).Close()
	}))
	s, url, _ := serve(t, r, nil)
	s.threads = streamThread{}
	c, err := sdk.New("http"+strings.TrimPrefix(url, "ws"), sdk.Options{Bearer: "valid"})
	check(t, err)
	defer c.Close()
	events := make(chan rpckit.Batch[harnesskit.Event], 3)
	failures := make(chan error, 3)
	ends := make(chan sdk.StreamEnd, 1)
	ctx := rpckit.WithAPIVersion(t.Context(), "1.5.0")
	watch := sdk.WithStreamDisconnect(ctx, func(err error) { failures <- err })
	stop, err := sdk.Stream(watch, c, "core.thread.watch", map[string]string{"id": "ok"}, rpckit.Cursor{Generation: "new"},
		func(b rpckit.Batch[harnesskit.Event]) { events <- b }, func(e sdk.StreamEnd) { ends <- e })
	check(t, err)
	first := await(t, events)
	if c.Call(sdk.WithWebSocket(ctx), "core.thread.send", struct{}{}, nil) == nil {
		t.Fatal("expected disconnect")
	}
	if err := await(t, failures); err != net.ErrClosed {
		t.Fatal(err)
	}
	check(t, c.Reconnect(ctx))
	if batch := await(t, events); batch.SubscriptionID != first.SubscriptionID || batch.Generation != "new" {
		t.Fatal(batch)
	}
	check(t, stop())
	if end := await(t, ends); end.Reason != "unsubscribe" {
		t.Fatal(end)
	}
}
