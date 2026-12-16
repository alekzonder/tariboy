package modkit_test

import (
	"context"
	"log/slog"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/internal/testutil/storefixture"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestWorkflowSourceClientUnix(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"selectors", "close", "panic", "cancel", "revoke", "stop"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "workflows", "demo")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			f := storefixture.New(t, t.TempDir(), nil)
			if _, err := f.Catalog.Add(t.Context(), "team", root, ""); err != nil {
				t.Fatal(err)
			}
			reg := modulehost.NewTokenRegistry(nil)
			token, err := reg.Mint(modulehost.Identity{Name: "reader", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermStoresWorkflowsRead}})
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Stores: f.Provider, Log: slog.New(slog.DiscardHandler)})
			defer api.StopOperations()
			client := moduleapitest.Serve(t, api, token)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if action == "selectors" {
				for selector, want := range map[string]modkit.CoreError{
					"team":         {Status: 400, Code: "bad_store", Msg: `invalid Store selector "team" (want store/workflow)`},
					"other/demo":   {Status: 404, Code: "store_not_found", Msg: "Store not found: other"},
					"team/missing": {Status: 500, Code: "internal", Msg: "internal error, see daemon log"},
				} {
					_, err := client.OpenWorkflowSource(ctx, selector)
					if !reflect.DeepEqual(err, &want) {
						t.Fatalf("%s: got %#v, want %#v", selector, err, want)
					}
				}
				return
			}
			lease, err := client.OpenWorkflowSource(ctx, "team/demo")
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused {
					t.Error("check reused connection")
				}
			}}
			if err := lease.Check(httptrace.WithClientTrace(ctx, trace)); err != nil || lease.Path != dir {
				t.Fatalf("path %q, check %v", lease.Path, err)
			}
			switch action {
			case "close":
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() {
						if err := lease.Close(); err != nil {
							t.Error(err)
						}
					})
				}
				wg.Wait()
			case "panic":
				func() {
					defer func() {
						if recover() != "boom" {
							t.Error("missing panic")
						}
					}()
					defer lease.Close()
					panic("boom")
				}()
				next, err := client.OpenWorkflowSource(ctx, "team/demo")
				if err != nil {
					t.Fatal(err)
				}
				defer next.Close()
			case "cancel":
				cancel()
			case "stop":
				api.StopOperations()
			case "revoke":
				reg.Revoke(token)
			}
			if err := lease.Check(t.Context()); err == nil {
				t.Fatal("checked dead lease")
			}
		})
	}
}
