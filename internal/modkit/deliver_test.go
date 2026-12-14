package modkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestModuleServesDeliver(t *testing.T) {
	t.Parallel()
	var got []modproto.Letter
	fail := false
	m := &Module{Name: "tickets", Deliver: func(_ context.Context, l modproto.Letter) error {
		got = append(got, l)
		if fail {
			return errors.New("busy")
		}
		return nil
	}}
	deliver := func(h http.Handler, body string) int {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("POST", "/deliver", strings.NewReader(body)))
		return rr.Code
	}
	body := `{"letter":{"id":"m-1","seq":7,"from":"agent:alice","to":"ticket:a","body":"hi","data":{"k":"v"},"attempts":3}}`
	if code := deliver(m.Handler(), body); code != 200 {
		t.Fatalf("deliver = %d; want 200", code)
	}
	if len(got) != 1 || got[0].ID != "m-1" || got[0].Seq != 7 || got[0].To != "ticket:a" || got[0].Data["k"] != "v" {
		t.Fatalf("letter = %+v", got)
	}
	fail = true
	if code := deliver(m.Handler(), body); code != 500 {
		t.Fatalf("deliver of a failing module = %d; want 500", code)
	}
	if code := deliver(m.Handler(), `{`); code != 400 {
		t.Fatalf("deliver of a bad body = %d; want 400", code)
	}
	if code := deliver((&Module{Name: "plain"}).Handler(), body); code != 404 {
		t.Fatalf("deliver without Deliver = %d; want 404", code)
	}
}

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
	reg := plugins.NewTokenRegistry(nil)
	tok, err := reg.Mint(plugins.Identity{Name: "tickets", Protocol: 2,
		Permissions: []string{modproto.PermMailAddresses}, AddressSchemes: []string{"ticket"}})
	if err != nil {
		t.Fatal(err)
	}
	book := &fakeAddresses{held: map[string]bool{}}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Addresses: book,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	client := NewClient(serveUnix(t, api), tok)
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
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 400 || ce.Code != "invalid_argument" {
		t.Fatalf("add of a foreign scheme = %v", err)
	}
}
