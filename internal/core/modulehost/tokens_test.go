package modulehost

import (
	"bytes"
	"sync"
	"testing"
)

func TestTokenLifecycle(t *testing.T) {
	t.Parallel()
	reg := NewTokenRegistry(bytes.NewReader(bytes.Repeat([]byte{0xCD}, 1024)))
	tok, err := reg.Mint(Identity{Name: "echo", Send: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 4 || tok[:4] != "plg-" {
		t.Fatalf("token shape wrong: %q", tok)
	}
	id, ok := reg.Resolve(tok)
	if !ok || id.Name != "echo" || !id.Send {
		t.Fatalf("resolve = %+v ok=%v", id, ok)
	}
	reg.Revoke(tok)
	if _, ok := reg.Resolve(tok); ok {
		t.Fatal("revoked token still resolves")
	}
	if _, ok := reg.Resolve("plg-bogus"); ok {
		t.Fatal("unknown token resolved")
	}
}

func resolveLiveToken(t *testing.T, reg *TokenRegistry, token string) Identity {
	t.Helper()
	id, ok := reg.Resolve(token)
	if !ok || id.Lifetime() == nil {
		t.Fatal("token did not resolve with a lifetime")
	}
	select {
	case <-id.Lifetime():
		t.Fatal("token lifetime already ended")
	default:
	}
	return id
}

func TestOperationTokenLifetime(t *testing.T) {
	t.Parallel()
	reg := NewTokenRegistry(nil)
	first, err := reg.Mint(Identity{Name: "tasks"})
	if err != nil {
		t.Fatal(err)
	}
	id := resolveLiveToken(t, reg, first)
	second, err := reg.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	next := resolveLiveToken(t, reg, second)
	if next.Lifetime() == id.Lifetime() {
		t.Fatal("minting a resolved identity did not create a fresh lifetime")
	}
	if again := resolveLiveToken(t, reg, first); again.Lifetime() != id.Lifetime() {
		t.Fatal("resolving the same token changed its lifetime")
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Go(func() {
			<-start
			reg.Revoke(first)
		})
	}
	close(start)
	wg.Wait()
	select {
	case _, open := <-id.Lifetime():
		if open {
			t.Fatal("revocation sent a value on the lifetime channel")
		}
	default:
		t.Fatal("revoked lifetime still open")
	}
	if _, ok := reg.Resolve(first); ok {
		t.Fatal("revoked token still resolves")
	}
	if got := resolveLiveToken(t, reg, second); got.Lifetime() != next.Lifetime() {
		t.Fatal("revoking the first token changed the second")
	}
}

func TestMintUnique(t *testing.T) {
	t.Parallel()
	reg := NewTokenRegistry(nil)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		tok, err := reg.Mint(Identity{Name: "a"})
		if err != nil {
			t.Fatal(err)
		}
		if seen[tok] {
			t.Fatalf("duplicate token %q", tok)
		}
		seen[tok] = true
	}
	if reg.Count() != 100 {
		t.Fatalf("count = %d", reg.Count())
	}
}
