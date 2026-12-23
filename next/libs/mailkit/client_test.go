package mailkit

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
)

type callerFunc func(context.Context, string, any, any) error

func (f callerFunc) Call(ctx context.Context, method string, params, result any) error {
	return f(ctx, method, params, result)
}

func TestClientMethods(t *testing.T) {
	ctx := t.Context()
	client := func(name string, want any) Client {
		return Client{RPC: callerFunc(func(got context.Context, method string, params, result any) error {
			if got != ctx || method != "core.mail."+name || !reflect.DeepEqual(params, want) {
				t.Fatalf("%s: %v", method, params)
			}
			letter := Letter{ID: 42}
			if name == "send" || name == "list" {
				*result.(*[]Letter) = []Letter{letter}
			} else {
				*result.(*Letter) = letter
			}
			return nil
		})}
	}
	send := SendParams{To: []string{"agent:alice"}, Text: "question", IfInstance: "agent_1"}
	if got, err := client("send", send).Send(ctx, send); err != nil || len(got) != 1 || got[0].ID != 42 {
		t.Fatal(got, err)
	}
	list := ListParams{Sent: true, After: 9}
	if got, err := client("list", list).List(ctx, list); err != nil || len(got) != 1 || got[0].ID != 42 {
		t.Fatal(got, err)
	}
	reply := ReplyParams{ID: 31, Text: "answer"}
	if got, err := client("reply", reply).Reply(ctx, reply); err != nil || got.ID != 42 {
		t.Fatal(got, err)
	}
	if got, err := client("read", ReadParams{ID: 42}).Read(ctx, 42); err != nil || got.ID != 42 {
		t.Fatal(got, err)
	}
	if got, err := client("ack", ReadParams{ID: 42}).Ack(ctx, 42); err != nil || got.ID != 42 {
		t.Fatal(got, err)
	}
}

func TestCurrentPagesByLastLetterID(t *testing.T) {
	for _, finalErr := range []error{nil, errors.New("disconnected")} {
		cursors := []int64{0, 7, 21}
		pages := [][]Letter{{{ID: 2}, {ID: 7}}, {{ID: 21}}, {}}
		c := Client{RPC: callerFunc(func(_ context.Context, method string, params, result any) error {
			if method != "core.mail.current" || len(cursors) == 0 || params != (CurrentParams{After: cursors[0]}) {
				t.Fatalf("%s: %v", method, params)
			}
			*result.(*[]Letter) = pages[0]
			cursors, pages = cursors[1:], pages[1:]
			if len(pages) == 0 {
				return finalErr
			}
			return nil
		})}
		got, err := c.Current(t.Context())
		if len(cursors) != 0 || err != finalErr {
			t.Fatal(cursors, err)
		}
		if finalErr != nil && got != nil {
			t.Fatal("returned partial result", got)
		}
		if finalErr == nil && !slices.Equal(got, []Letter{{ID: 2}, {ID: 7}, {ID: 21}}) {
			t.Fatal(got)
		}
	}
}

func TestPolicyBoundaries(t *testing.T) {
	p := DefaultPolicy()
	p.MaxBatchSize = p.MaxMessageSize
	p.MaxResultSize = p.MaxMessageSize + 1024
	p.ErrorRetryMaxDelay = p.ErrorRetryDelay
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Policy){
		func(p *Policy) { p.PageSize = 0 },
		func(p *Policy) { p.MaxBatchSize-- },
		func(p *Policy) { p.MaxResultSize-- },
		func(p *Policy) { p.ErrorRetryMaxDelay-- },
	} {
		bad := p
		change(&bad)
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestCurrentRejectsNonIncreasingIDs(t *testing.T) {
	for _, page := range [][]Letter{{{ID: 7}}, {{ID: 6}}, {{ID: 9}, {ID: 8}}} {
		calls := 0
		c := Client{RPC: callerFunc(func(_ context.Context, _ string, _ any, result any) error {
			calls++
			switch calls {
			case 1:
				*result.(*[]Letter) = []Letter{{ID: 7}}
			case 2:
				*result.(*[]Letter) = page
			default:
				t.Fatal("requested more mail after invalid page", page)
			}
			return nil
		})}
		if got, err := c.Current(t.Context()); err == nil || got != nil || calls != 2 {
			t.Fatal(got, err, calls)
		}
	}
}
