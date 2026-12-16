package modkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeAddresses is the address book of the module API in the client tests.
type fakeAddresses struct {
	mu    sync.Mutex
	calls []string
	held  map[string]bool
}

func (f *fakeAddresses) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeAddresses) SetAddressesGuarded(module string, addresses []string, admit func() error) (int, error) {
	if err := admit(); err != nil {
		return 0, err
	}
	f.record("set " + module + " " + strings.Join(addresses, ","))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = map[string]bool{}
	for _, a := range addresses {
		f.held[a] = true
	}
	return len(f.held), nil
}

func (f *fakeAddresses) AddAddressGuarded(module, address string, admit func() error) error {
	if err := admit(); err != nil {
		return err
	}
	f.record("add " + module + " " + address)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held[address] = true
	return nil
}

func (f *fakeAddresses) RemoveAddressGuarded(module, address string, admit func() error) error {
	if err := admit(); err != nil {
		return err
	}
	f.record("remove " + module + " " + address)
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.held, address)
	return nil
}

func (f *fakeAddresses) AddressCount(string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.held), nil
}

func (f *fakeAddresses) Position() (int64, error) { return 42, nil }

func TestClientMailAddresses(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok, err := reg.Mint(modulehost.Identity{Name: "tickets", Protocol: 2,
		Permissions: []string{modproto.PermMailAddresses}, AddressSchemes: []string{"ticket"}})
	if err != nil {
		t.Fatal(err)
	}
	book := &fakeAddresses{held: map[string]bool{}}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Addresses: book,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	client := modkit.NewClient(serveUnix(t, api), tok)
	ctx := context.Background()

	if err := client.SetMailAddresses(ctx, []string{"ticket:a", "ticket:b"}); err != nil {
		t.Fatal(err)
	}
	if err := client.AddMailAddress(ctx, "ticket:c.d-e"); err != nil {
		t.Fatal(err)
	}
	if err := client.RemoveMailAddress(ctx, "ticket:c.d-e"); err != nil {
		t.Fatal(err)
	}
	if err := client.RemoveMailAddress(ctx, "ticket:a"); err != nil {
		t.Fatal(err)
	}
	if seq, err := client.MailPosition(ctx); err != nil || seq != 42 {
		t.Fatalf("position = %d, %v", seq, err)
	}
	want := []string{"set tickets ticket:a,ticket:b", "add tickets ticket:c.d-e",
		"remove tickets ticket:c.d-e", "remove tickets ticket:a"}
	if !reflect.DeepEqual(book.calls, want) {
		t.Fatalf("calls = %v; want %v", book.calls, want)
	}
	err = client.AddMailAddress(ctx, "note:a")
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "invalid_argument" {
		t.Fatalf("add of a foreign scheme = %v", err)
	}
}
