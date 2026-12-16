package agent

import (
	"errors"
	"math/rand"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ErrInvalidName is returned by Store.Create (and reported by callers) when an
// agent name fails ValidName. It exists so a traversing/malformed name can be
// distinguished from other persistence errors.
var ErrInvalidName = errors.New("invalid agent name")

// ValidName shares the module protocol's agent grammar. The loop manager and
// store rely on it to reject path traversal before joining agent paths.
func ValidName(name string) bool { return modproto.ValidAgentName(name) }

var adjectives = []string{
	"quiet", "brave", "calm", "eager", "gentle", "keen", "lively", "mellow",
	"nimble", "proud", "swift", "witty", "bold", "clever", "daring", "fond",
}

var nouns = []string{
	"otter", "falcon", "badger", "heron", "lynx", "marmot", "raven", "sparrow",
	"panda", "tapir", "gecko", "ibis", "koala", "moose", "newt", "quokka",
}

// GenerateName returns a docker-style adjective-noun label; r is injected for tests.
func GenerateName(r *rand.Rand) string {
	return adjectives[r.Intn(len(adjectives))] + "-" + nouns[r.Intn(len(nouns))]
}
