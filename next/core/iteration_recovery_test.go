package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestSessionRecoveryWithoutResult(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		checkpoint              string
		delivery, session, turn string
	}{
		{`{"iteration_id":"a","session_id":"sid","turn_id":"turn","delivery":"accepted"}`, "accepted", "sid", "turn"},
		{`{"iteration_id":"a","session_id":"sid","delivery":"pending"}`, "unknown", "sid", ""},
		{`{"iteration_id":"b","session_id":"foreign","delivery":"accepted"}`, "unknown", "", ""},
		{`{"iteration_id":"a","session_id":"sid","delivery":"rejected"}`, "unknown", "", ""},
		{`{"iteration_id":"a"`, "unknown", "", ""},
	} {
		if err := os.WriteFile(filepath.Join(dir, "binding.json"), []byte(tc.checkpoint), 0600); err != nil {
			t.Fatal(err)
		}
		it := Iteration{ID: "a"}
		sessionResult(&it, dir, shim.IterationResult{}, os.ErrNotExist)
		if it.Delivery != tc.delivery || it.SessionID != tc.session || it.TurnID != tc.turn {
			t.Fatalf("recovered %+v from %s", it, tc.checkpoint)
		}
	}
}

func TestIterationOutputBudget(t *testing.T) {
	out := IterationOutput{ID: "iter", Status: "running", CWD: "/project"}
	for i := range 64 {
		p := harnesskit.Event{Kind: "permission", PermissionID: strconv.Itoa(i)}
		raw, _ := json.Marshal(p)
		p.ItemID = strings.Repeat("x", (8<<10)-len(raw))
		out.Permissions = append(out.Permissions, p)
	}
	out.Events = []harnesskit.Event{{Text: strings.Repeat("x", (512<<10)-1024)}, {Text: "tail"}}
	for range 2 {
		snapshot, err := out.bounded()
		raw, _ := json.Marshal(snapshot)
		if err != nil || len(raw) > storage.PageBytes || !snapshot.Gap || len(snapshot.Events) != 1 || snapshot.Events[0].Text != "tail" || len(snapshot.Permissions) != 64 {
			t.Fatalf("snapshot: %d bytes, %d events, %d permissions, gap=%v, err=%v", len(raw), len(snapshot.Events), len(snapshot.Permissions), snapshot.Gap, err)
		}
	}
}
