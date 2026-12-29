package shim

import (
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestBootstrapPolicy(t *testing.T) {
	const parent = "00-11111111111111111111111111111111-2222222222222222-01"
	ctx := observe.Extract(t.Context(), parent)
	if Traceparent(ctx) != "" || Bootstrap(ctx) != nil {
		t.Fatal("ungated launch")
	}
	for _, tracing := range []bool{false, true} {
		policy := observe.Policy{Tracing: tracing, Logs: true}
		boot := Bootstrap(WithPolicy(ctx, policy))
		want := ""
		if tracing {
			want = parent
		}
		if boot == nil || boot.Traceparent != want || boot.Policy != policy {
			t.Fatal(boot)
		}
		got, b := boot.open(t.Context())
		if b == nil || observe.Parent(got) != want {
			t.Fatal("wrong child context")
		}
	}
}
