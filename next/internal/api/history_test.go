package api

import (
	"context"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestHistoryPages(t *testing.T) {
	ctx := WithIdentity(t.Context(), "installation", "alice")
	calls := 0
	reader := func(_ context.Context, id, run, cursor string) (harnesskit.HistoryPage, error) {
		calls++
		if id != "thread" || run != "run" {
			t.Fatal(id, run)
		}
		if cursor == "" {
			return harnesskit.HistoryPage{Next: "native", Events: []harnesskit.Event{{Text: "private"}}}, nil
		}
		if cursor != "native" {
			t.Fatal("wrong native cursor")
		}
		return harnesskit.HistoryPage{Events: []harnesskit.Event{{Text: "first"}}}, nil
	}
	p := historyPageRequest{ID: "thread", RunID: "run"}
	first, err := historyPages(reader)(ctx, p)
	if err != nil || first.Next == "" || strings.Contains(first.Next, "private") {
		t.Fatal(err)
	}
	p.Cursor = first.Next
	for _, wrong := range []historyPageRequest{
		{ID: "other", RunID: "run", Cursor: p.Cursor},
		{ID: "thread", RunID: "other", Cursor: p.Cursor},
		{ID: "thread", RunID: "run", Cursor: p.Cursor + "x"},
		{ID: "thread", RunID: "run", Cursor: strings.Repeat("x", 65536)},
	} {
		if _, err := historyPages(reader)(ctx, wrong); err == nil {
			t.Fatal("accepted wrong cursor")
		}
	}
	for _, other := range []context.Context{t.Context(), WithIdentity(ctx, "installation", "bob"), WithIdentity(ctx, "other", "alice")} {
		if _, err := historyPages(reader)(other, p); err == nil {
			t.Fatal("cross-account cursor")
		}
	}
	if calls != 1 {
		t.Fatal("contacted harness for invalid cursor")
	}
	for range 2 {
		last, err := historyPages(reader)(ctx, p)
		if err != nil || len(last.Events) != 1 || last.Events[0].Text != "first" || last.Next != "" {
			t.Fatal(err)
		}
	}
}
