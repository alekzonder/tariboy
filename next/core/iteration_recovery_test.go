package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/core/shim"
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
