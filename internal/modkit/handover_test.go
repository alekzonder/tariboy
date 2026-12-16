package modkit

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func TestStrictHandoverRoundTrip(t *testing.T) {
	// The synthetic grant mutates the shared allowlist. Keep this test sequential.
	const name, table = "synthetic", "example"
	if _, exists := store.LegacyModuleTables[name]; exists {
		t.Fatal("synthetic grant would replace a real module")
	}
	store.LegacyModuleTables[name] = []string{table}
	t.Cleanup(func() { delete(store.LegacyModuleTables, name) })
	st := storetest.Open(t)
	if _, err := st.DB.Exec(`CREATE TABLE example (id INTEGER PRIMARY KEY AUTOINCREMENT, cost REAL, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	const last = 1<<53 + 1
	want := []map[string]any{
		{"id": json.Number("1"), "cost": json.Number("0.10000000000000002"), "note": "a\x00b�🦀"},
		{"id": json.Number("5"), "cost": nil, "note": "123"},
		{"id": json.Number("9007199254740993"), "cost": json.Number("-1.25"), "note": nil},
	}
	for _, row := range want {
		if _, err := st.DB.Exec("INSERT INTO example VALUES (?,?,?)", row["id"], row["cost"], row["note"]); err != nil {
			t.Fatal(err)
		}
	}
	start := func() *modkit.StrictHandover {
		reg := modulehost.NewTokenRegistry(nil)
		token, err := reg.Mint(modulehost.Identity{Name: name, Protocol: 2, Bundled: true, LegacyTables: []string{table}})
		if err != nil {
			t.Fatal(err)
		}
		api := moduleapi.New(moduleapi.Config{Tokens: reg, Handover: moduleapi.NewStoreHandover(st.DB, nil)})
		return strictClient(t, modkit.NewClient(serveUnix(t, api), token))
	}
	c := start()
	ctx := t.Context()
	first, err := c.Handover(ctx, table, 0, 1)
	if err != nil || !first.More || first.Next != 1 {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if err := st.Compact(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Handover(ctx, table, first.Next, 1); !modkit.IsHandoverRestarted(err) {
		t.Fatalf("expected a restart after compaction, got %v", err)
	}
	var rows []map[string]any
	var after int64
	for i, row := range want {
		page, err := c.Handover(ctx, table, after, 1)
		if err != nil || page.Done || page.More != (i < len(want)-1) || strconv.FormatInt(page.Next, 10) != row["id"].(json.Number).String() {
			t.Fatalf("page %d = %+v, %v", i, page, err)
		}
		if (after == 0 && (page.Sequence == nil || *page.Sequence != last)) || (after != 0 && page.Sequence != nil) {
			t.Fatalf("page %d has wrong sequence", i)
		}
		rows = append(rows, page.Rows...)
		after = page.Next
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %#v", rows)
	}
	empty, err := c.Handover(ctx, table, after, 1)
	if err != nil || empty.Rows == nil || len(empty.Rows) != 0 || empty.More || empty.Done || empty.Next != last {
		t.Fatalf("empty page = %+v, %v", empty, err)
	}
	var ce *modkit.CoreError
	if _, err := c.Handover(ctx, "other", 0, 1); !errors.As(err, &ce) || ce.Status != 403 || ce.Code != "forbidden" || strings.Contains(err.Error(), "other") {
		t.Fatalf("expected a sanitized denial, got %v", err)
	}
	if err := c.HandoverDone(ctx, table); err != nil {
		t.Fatal(err)
	}
	c = start()
	if err := c.HandoverDone(ctx, table); err != nil {
		t.Fatal(err)
	}
	if page, err := c.Handover(ctx, table, 0, 1); err != nil || !page.Done || len(page.Rows) != 0 {
		t.Fatalf("completed page = %+v, %v", page, err)
	}
}

func strictClient(t *testing.T, client *modkit.Client) *modkit.StrictHandover {
	t.Helper()
	env := modkit.Env{Core: client}
	h, err := modkit.NewStrictHandover(env.Core)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
