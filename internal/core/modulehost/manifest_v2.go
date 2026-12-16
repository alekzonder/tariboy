package modulehost

import (
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

type publication = modulemanifest.Publication

// Keep historic declarations readable for inspection and repair. Check their
// previously ignored constraints before install and launch.
func checkProvider(consumer, name, required string, provider Manifest) error {
	if provider.Name != name || !ValidName(name) {
		return unmet("module %s requires module %s", consumer, name)
	}
	if required == "" || required == "*" {
		return nil
	}
	value, floor := strings.CutPrefix(required, ">=")
	want, ok := modulemanifest.ParseVersionTriple(value)
	if !ok {
		return unmet("module %s has invalid requires.modules constraint %q for %s", consumer, required, name)
	}
	have, known := modulemanifest.ParseVersionTriple(provider.Version)
	if !known || (have != want && (!floor || slices.Compare(have[:], want[:]) < 0)) {
		return unmet("module %s requires %s %s (installed %s)", consumer, name, required, provider.Version)
	}
	return nil
}

// Publication returns the approved contract for the authenticated issuer.
func (id Identity) Publication(typ string) (int, *jsonschema.Schema) {
	if !id.Approved(modproto.PermEventsPublishPrefix+typ) || modulemanifest.EventOwner(typ) != id.Name {
		return 0, nil
	}
	pub := id.publications[typ]
	return pub.Version, pub.Schema
}
