package modulehost

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"sync"
)

// Identity is the scoped identity a valid module token resolves to.
type Identity struct {
	Name string
	Send bool
	// Protocol is the manifest protocol: 1 for a module, 2 for a module.
	Protocol int
	// Permissions, AgentFields, Senders, LegacyKeyPrefixes, Events and
	// LegacyTables come from the manifest of a protocol 2 module.
	Permissions       []string
	AgentFields       []string
	Senders           []string
	LegacyKeyPrefixes []string
	Events            []string
	publications      map[string]publication
	LegacyTables      []string
	// Kinds are the letter kinds of mail.kinds; AddressSchemes are
	// mail.address_schemes.
	Kinds          []string
	AddressSchemes []string
	// Bundled marks a core module shipped with the daemon.
	Bundled bool

	// Only the host can mint this for an embedded module or a verified Tasks life.
	approved []string
	trusted  bool
	lifetime chan struct{}
}

// Lifetime returns the channel unique to this token, closed on revocation.
func (id Identity) Lifetime() <-chan struct{} { return id.lifetime }

// RequiresAgentIncarnation distinguishes trusted writers shipped with the
// host from ordinary modules that may still use the original v1 request.
func (id Identity) RequiresAgentIncarnation() bool { return id.trusted }

// TokenRegistry maps short-lived module-tokens to scoped identities. In-memory
// only; minted at module start, revoked at stop, re-minted on restart.
type TokenRegistry struct {
	mu     sync.RWMutex
	rand   io.Reader
	tokens map[string]Identity
}

func NewTokenRegistry(r io.Reader) *TokenRegistry {
	if r == nil {
		r = rand.Reader
	}
	return &TokenRegistry{rand: r, tokens: map[string]Identity{}}
}

func (t *TokenRegistry) Mint(id Identity) (string, error) {
	id.approved = nil
	return t.mint(id, false)
}

func (t *TokenRegistry) mint(id Identity, trusted bool) (string, error) {
	id.trusted = trusted
	var b [24]byte
	if _, err := io.ReadFull(t.rand, b[:]); err != nil {
		return "", err
	}
	tok := "plg-" + hex.EncodeToString(b[:])
	id.lifetime = make(chan struct{})
	t.mu.Lock()
	t.tokens[tok] = id
	t.mu.Unlock()
	return tok, nil
}

func (t *TokenRegistry) Resolve(token string) (Identity, bool) {
	t.mu.RLock()
	id, ok := t.tokens[token]
	t.mu.RUnlock()
	return id, ok
}

func (t *TokenRegistry) Revoke(token string) {
	t.mu.Lock()
	if id, ok := t.tokens[token]; ok {
		delete(t.tokens, token)
		close(id.lifetime)
	}
	t.mu.Unlock()
}

func (t *TokenRegistry) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.tokens)
}
