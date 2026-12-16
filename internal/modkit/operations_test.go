package modkit

import (
	"context"
	"net/http/httptrace"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var (
	createBuild  = modproto.OperationCreateRequest{Kind: "workflow.build", Path: "/demo"}
	buildSuccess = modproto.OperationFinishRequest{WorkflowResult: &modproto.WorkflowImageBuildResult{
		Name: "demo", Version: "1", Digest: "abc", Tags: []string{},
	}}
	buildFailure = modproto.OperationFinishRequest{Failure: &modproto.OperationFailure{Code: "broken", Message: "bad build"}}
)

func TestOperationClientUnix(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"success", "failure", "revoke", "close", "cancel", "panic"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			st := &operations.Store{DB: storetest.Open(t).DB, Dir: t.TempDir()}
			runner := operations.NewRunner(t.Context(), st, nil, nil)
			t.Cleanup(runner.Shutdown)
			reg := modulehost.NewTokenRegistry(nil)
			token, err := reg.Mint(modulehost.Identity{Name: "builder", Bundled: true, Protocol: 2, Permissions: []string{modproto.PermOperationsWrite}})
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Operations: runner})
			client := modkit.NewClient(serveUnix(t, api), token)
			module, cancel := context.WithCancel(t.Context())
			defer cancel()
			lease, err := client.OpenOperation(module, createBuild)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			op := lease.Started.Operation
			if op.ID <= 0 || op.Kind != createBuild.Kind || op.Status != operations.StatusRunning {
				t.Fatalf("opening reply = %+v", op)
			}
			lease.Started.Operation.ID++ // The public view must not redirect either write.
			var reply modproto.OperationStarted
			switch action {
			case "success", "failure":
				trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
					if info.Reused {
						t.Error("operation write reused a connection")
					}
				}}
				ctx := httptrace.WithClientTrace(module, trace)
				if err := lease.Append(ctx, "done 100%"); err != nil {
					t.Fatal(err)
				}
				select {
				case <-lease.Done():
					t.Fatal("lease released before finish")
				default:
				}
				req := buildSuccess
				if action == "failure" {
					req = buildFailure
				}
				reply, err = lease.Finish(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				rec, ok, err := st.Get(op.ID)
				if err != nil || !ok || !reflect.DeepEqual(operations.View(rec), reply.Operation) {
					t.Fatalf("stored = %+v, %v, %v, reply = %+v", rec, ok, err, reply)
				}
				log, err := st.ReadLog(op.ID, 0)
				if err != nil || !strings.Contains(log.Content, "done 100%") {
					t.Fatalf("log = %q, %v", log.Content, err)
				}
			case "revoke":
				reg.Revoke(token)
			case "close":
				if err := lease.Close(); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			case "panic":
				func() {
					defer func() {
						if recover() != "builder panic" {
							t.Fatal("missing builder panic")
						}
					}()
					defer lease.Close()
					panic("builder panic")
				}()
			}
			select {
			case <-lease.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("lease not released")
			}
			if reply.Operation.ID == 0 && !testutil.WaitFor(5*time.Second, func() bool {
				rec, ok, err := st.Get(op.ID)
				return err == nil && ok && rec.Status == operations.StatusFailed && rec.ErrorCode == "module_unavailable"
			}) {
				t.Fatal("disconnected build not marked failed")
			}
		})
	}
}
