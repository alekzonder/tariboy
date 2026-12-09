package daemon

import "testing"

// The mail event hook wakes address delivery for a recipient whose scheme is
// not one of the core's.
func TestModuleAddressIsAForeignScheme(t *testing.T) {
	t.Parallel()
	for to, want := range map[string]bool{
		"ticket:a": true, "note:x.y-z": true,
		"agent:alice": false, "user:customer": false, "plugin:echo": false,
		"system:tariboyd": false, "queue:OPS": false, "group:dev": false, "nocolon": false,
	} {
		if got := moduleAddress(to); got != want {
			t.Errorf("moduleAddress(%q) = %v; want %v", to, got, want)
		}
	}
}
