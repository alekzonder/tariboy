package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestStreamDeliveryDuringReconnect(t *testing.T) {
	for _, action := range []string{"resume", "history", "stop", "complete", "close"} {
		t.Run(action, func(t *testing.T) {
			r := new(rpckit.Registry)
			reads := make(chan uint64, 3)
			check(t, rpckit.Register(r, "daemon.stream", func(ctx context.Context, in map[string]json.RawMessage) (bool, error) {
				var id string
				var after uint64
				_ = json.Unmarshal(in["id"], &id)
				_ = json.Unmarshal(in["after"], &after)
				reads <- after
				return true, rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.streamed", rpckit.Batch[string]{SubscriptionID: id, Page: rpckit.Page[string]{Generation: "g", Seq: after + 1, Events: []string{"item"}, Complete: action == "complete"}})
			}))
			check(t, rpckit.Register(r, "daemon.unwatch", func(context.Context, map[string]string) (bool, error) { return true, nil }))
			check(t, rpckit.Register(r, "core.history", func(context.Context, struct{}) (bool, error) { return true, nil }))
			discovered := make(chan bool, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path == "/openrpc.json" {
					discovered <- true
					fmt.Fprint(w, `{"x-tariboy-apis":{"core":"1.5.0"},"methods":[{"name":"core.history","x-tariboy-transports":["ws"]},{"name":"core.log","x-tariboy-transports":["ws"],"x-tariboy-stream":{"mode":"buffered"}},{"name":"daemon.stream","x-tariboy-transports":["ws"]}]}`)
					return
				}
				r.ServeHTTP(w, q)
			}))
			defer server.Close()
			c := client(t, server.URL, Options{Anonymous: true})
			started := make(chan uint64, 3)
			end := make(chan StreamEnd, 2)
			release := make(chan bool)
			stopped := make(chan error, 1)
			ctx := rpckit.WithAPIVersion(t.Context(), "1.5.0")
			var stop func() error
			var err error
			stop, err = Stream(ctx, c, "core.log", struct{}{}, rpckit.Cursor{}, func(b rpckit.Batch[string]) {
				started <- b.Seq
				if b.Seq == 1 {
					<-release
					if action == "history" {
						refresh, cancel := context.WithTimeout(WithWebSocket(ctx), time.Second)
						defer cancel()
						stopped <- c.Call(refresh, "core.history", struct{}{}, nil)
					} else if action == "stop" {
						stopped <- stop()
					}
				}
			}, func(e StreamEnd) { end <- e })
			check(t, err)
			await(t, discovered)
			await(t, reads)
			await(t, started)
			restored := make(chan error, 1)
			if action == "close" {
				check(t, c.Close())
			} else {
				go func() { restored <- c.Reconnect(ctx) }()
				await(t, discovered)
			}
			select {
			case <-end:
				t.Error("ended during callback")
			case <-reads:
				t.Error("restored during callback")
			case <-time.After(60 * time.Millisecond):
			}
			close(release)
			if action == "stop" || action == "history" {
				check(t, await(t, stopped))
			}
			if action != "close" {
				check(t, await(t, restored))
			}
			if action == "resume" || action == "history" {
				if t.Failed() {
					return
				}
				if after := await(t, reads); after != 1 {
					t.Fatal(after)
				}
				if seq := await(t, started); seq != 2 {
					t.Fatal(seq)
				}
				check(t, stop())
			}
			reason := "unsubscribe"
			if action == "complete" {
				reason = "complete"
			}
			if e := await(t, end); e.Reason != reason || len(reads) > 0 {
				t.Fatal(e)
			}
		})
	}
}
