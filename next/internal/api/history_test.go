package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestHistoryPages(t *testing.T) {
	ctx := WithIdentity(t.Context(), "installation", "alice")
	calls := 0
	read := historyPages(func(_ context.Context, id, run string) ([]harnesskit.Event, error) {
		calls++
		if id != "thread" || run != "run" {
			t.Fatal(id, run)
		}
		return []harnesskit.Event{
			{Seq: 1, Kind: "user", Text: "question"},
			{Seq: 2, Kind: "tool", Command: strings.Repeat("<", 100000)},
			{Seq: 3, Kind: "message", Text: strings.Repeat("&", 100000)},
		}, nil
	})
	p := historyPageRequest{ID: "thread", RunID: "run"}
	first, err := read(ctx, p)
	if err != nil || first.Next == "" || len(first.Events) != 2 {
		t.Fatal(err, len(first.Events))
	}
	p.Cursor = first.Next
	if _, err := read(WithIdentity(ctx, "installation", "bob"), p); err == nil {
		t.Fatal("cross-account cursor")
	}
	wrong := p
	wrong.RunID = "other"
	if _, err := read(ctx, wrong); err == nil {
		t.Fatal("cross-run cursor")
	}
	last, err := read(ctx, p)
	if err != nil || last.Next != "" || len(last.Events) != 1 || last.Events[0].Seq != 3 || calls != 1 {
		t.Fatal(err, len(last.Events), calls)
	}
	for _, page := range []historyPage{first, last} {
		if b, err := json.Marshal(page); err != nil || len(b) > rpckit.MaxMessageSize-4096 {
			t.Fatal(len(b), err)
		}
	}
	if _, err := read(ctx, p); err == nil {
		t.Fatal("reused cursor")
	}
}

func TestHistoryPageBoundaries(t *testing.T) {
	pages, err := splitHistory(nil)
	if err != nil || len(pages) != 1 || len(pages[0]) != 0 {
		t.Fatal("missing empty page")
	}
	if _, err := splitHistory([]harnesskit.Event{{Text: strings.Repeat("x", rpckit.MaxMessageSize)}}); err == nil {
		t.Fatal("oversized event silently dropped")
	}
}
