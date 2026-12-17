package modulehost

import (
	"reflect"
	"testing"
)

// TestSweepOwnerlessRemovesOnlyOwnersThatAreGone: an owner with an installed
// record, enabled or disabled, and an embedded module keep their data; an
// owner without either, also one with only the tombstone of a removed bundled
// module, is removed and named.
func TestSweepOwnerlessRemovesOnlyOwnersThatAreGone(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.Runner = nameRunner{} })
	if _, err := h.AddEmbedded(embeddedManifest()); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Record{
		{Name: "on", Version: "1.0.0", ProtocolVersion: 2, Exec: "run.sh", Enabled: true, State: "running"},
		{Name: "off", Version: "1.0.0", ProtocolVersion: 2, Exec: "run.sh", Enabled: false, State: "stopped"},
	} {
		if err := h.cfg.Store.Upsert(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.cfg.Store.AddTombstone("buried"); err != nil {
		t.Fatal(err)
	}
	var removed []string
	gone := h.SweepOwnerless([]string{"demo", "on", "off", "ghost", "buried"}, func(module string) error {
		removed = append(removed, module)
		return nil
	})
	want := []string{"ghost", "buried"}
	if !reflect.DeepEqual(gone, want) || !reflect.DeepEqual(removed, want) {
		t.Fatalf("SweepOwnerless = %v, removed %v; want %v", gone, removed, want)
	}
	if gone := h.SweepOwnerless(nil, func(string) error { t.Fatal("remove without owners"); return nil }); len(gone) != 0 {
		t.Fatalf("SweepOwnerless(nil) = %v", gone)
	}
}
