package modulehost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// addressManifest is the embedded module tickets with the address scheme
// ticket.
func addressManifest() Manifest {
	return Manifest{
		Name: "tickets", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermMailAddresses},
		Mail:        MailCaps{AddressSchemes: []string{"ticket"}},
	}
}

// deliveries records what a module's Deliver received; fail decides, per
// call number (from 1), whether that call fails.
type deliveries struct {
	mu   sync.Mutex
	seqs []int64
	fail func(call int) bool
}

func (d *deliveries) deliver(_ context.Context, l modproto.Letter) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seqs = append(d.seqs, l.Seq)
	if d.fail != nil && d.fail(len(d.seqs)) {
		return errors.New("busy")
	}
	return nil
}

func (d *deliveries) got() []int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.seqs)
}

// addressFixture is a host with a real mail service, the embedded module
// tickets served by modkit on its real socket, and a fallback timer the test
// fires.
type addressFixture struct {
	h     *Host
	mail  *mail.Mail
	fire  chan time.Time
	got   *deliveries
	env   EmbeddedEnv
	ready chan struct{}
}

func newAddressFixture(t *testing.T, fail func(call int) bool) *addressFixture {
	t.Helper()
	f := &addressFixture{fire: make(chan time.Time), got: &deliveries{fail: fail}, ready: make(chan struct{})}
	f.h = moduleHost(t, func(c *HostConfig) {
		f.mail = c.Mail.(*mail.Mail)
		c.AddressMail = f.mail
		c.AddressAfter = func(time.Duration) <-chan time.Time { return f.fire }
	})
	if err := f.mail.AddAddress("tickets", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	env, err := f.h.AddEmbedded(addressManifest())
	if err != nil {
		t.Fatal(err)
	}
	f.env = env
	return f
}

// serve serves the module on its socket and marks it running.
func (f *addressFixture) serve(t *testing.T) {
	t.Helper()
	m := &modkit.Module{Name: "tickets", Deliver: f.got.deliver}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = modkit.Serve(ctx, m, nil, modkit.ServeConfig{Socket: f.env.Socket, Workdir: f.env.Workdir,
			OnListening: func() { close(f.ready) }})
	}()
	t.Cleanup(func() { cancel(); <-done })
	<-f.ready
	if err := f.h.ServeEmbedded("tickets"); err != nil {
		t.Fatal(err)
	}
}

func (f *addressFixture) send(t *testing.T, n int) []int64 {
	t.Helper()
	var seqs []int64
	for range n {
		out, err := f.mail.Send(mail.Letter{From: "agent:alice", To: "ticket:a", Body: "x"})
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, out[0].Seq)
	}
	return seqs
}

func (f *addressFixture) waitGot(t *testing.T, want []int64) {
	t.Helper()
	if !testutil.WaitFor(5*time.Second, func() bool { return slices.Equal(f.got.got(), want) }) {
		t.Fatalf("delivered %v; want %v", f.got.got(), want)
	}
}

func (f *addressFixture) waitAllDelivered(t *testing.T) {
	t.Helper()
	if !testutil.WaitFor(5*time.Second, func() bool { return len(f.undelivered(t)) == 0 }) {
		t.Fatalf("undelivered = %v", f.undelivered(t))
	}
}

func (f *addressFixture) undelivered(t *testing.T) []int64 {
	t.Helper()
	letters, err := f.mail.Undelivered("tickets", 100)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, l := range letters {
		seqs = append(seqs, l.Seq)
	}
	return seqs
}

func TestAddressDeliveryInSeqOrder(t *testing.T) {
	t.Parallel()
	f := newAddressFixture(t, nil)
	seqs := f.send(t, 3)
	// Not running yet: a pass delivers nothing and the letters wait.
	if f.h.deliverAddressed(context.Background(), "tickets", nil) || len(f.got.got()) != 0 {
		t.Fatalf("a module that is not running got %v", f.got.got())
	}
	f.serve(t)
	f.waitGot(t, seqs)
	f.waitAllDelivered(t)
	letters, _ := f.mail.ListMatching(mail.Match{To: "ticket:a", Limit: 10})
	for _, l := range letters {
		if l.Attempts != 0 || l.DeadAt != "" {
			t.Fatalf("delivered letter = %+v; want no attempts and not dead", l)
		}
	}
}

func TestAddressDeliveryStopsTheBatchOnFailure(t *testing.T) {
	t.Parallel()
	f := newAddressFixture(t, func(call int) bool { return call == 2 })
	seqs := f.send(t, 3)
	f.serve(t)
	f.waitGot(t, seqs[:2])
	if got := f.undelivered(t); !slices.Equal(got, seqs[1:]) {
		t.Fatalf("undelivered after the failure = %v; want %v", got, seqs[1:])
	}
	// The retry waits for the fallback timer.
	f.fire <- time.Now()
	f.waitGot(t, []int64{seqs[0], seqs[1], seqs[1], seqs[2]})
	f.waitAllDelivered(t)
	letters, _ := f.mail.ListMatching(mail.Match{To: "ticket:a", Limit: 10})
	for _, l := range letters {
		if l.Attempts != 0 || l.DeadAt != "" {
			t.Fatalf("letter after a failed delivery = %+v; want no attempts and not dead", l)
		}
	}
}

func TestWakeAddressDeliveryWithoutTheFallback(t *testing.T) {
	t.Parallel()
	f := newAddressFixture(t, nil)
	first := f.send(t, 1)
	f.serve(t)
	// The start pass delivers the first letter, then the goroutine waits:
	// the fallback timer never fires in this test, so only the wake can
	// deliver the second.
	f.waitGot(t, first)
	second := f.send(t, 1)
	f.h.WakeAddressDelivery()
	f.waitGot(t, append(first, second...))
}

func TestAddressDeliveryStopsWithTheModule(t *testing.T) {
	t.Parallel()
	f := newAddressFixture(t, nil)
	f.serve(t)
	f.h.MarkEmbeddedDown("tickets")
	seqs := f.send(t, 1)
	f.h.WakeAddressDelivery()
	if f.h.deliverAddressed(context.Background(), "tickets", nil) || len(f.got.got()) != 0 {
		t.Fatalf("a module that is down got %v", f.got.got())
	}
	if got := f.undelivered(t); !slices.Equal(got, seqs) {
		t.Fatalf("undelivered = %v; want %v", got, seqs)
	}
}

func TestConcurrentAddressPassesNeverMoveTheCursorBack(t *testing.T) {
	t.Parallel()
	f := newAddressFixture(t, nil)
	seqs := f.send(t, 20)
	f.serve(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				f.h.WakeAddressDelivery()
				f.h.deliverAddressed(context.Background(), "tickets", nil)
			}
		})
	}
	wg.Wait()
	f.waitAllDelivered(t)
	// Concurrent passes may deliver a letter twice, but none is skipped.
	got := f.got.got()
	for _, seq := range seqs {
		if !slices.Contains(got, seq) {
			t.Fatalf("seq %d was never delivered; delivered %v", seq, got)
		}
	}
	// A late mark of an earlier letter does not move the cursor back.
	if err := f.mail.MarkDelivered("tickets", seqs[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.undelivered(t); len(got) != 0 {
		t.Fatalf("undelivered after a late mark = %v", got)
	}
}

func TestRemoveCallsOnModuleRemoved(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var removed []string
	h := moduleHost(t, func(c *HostConfig) {
		c.OnModuleRemoved = func(name string) error {
			mu.Lock()
			removed = append(removed, name)
			mu.Unlock()
			return nil
		}
	})
	rec := sampleRecord("echo")
	rec.Enabled = false
	if err := h.cfg.Store.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Disable("echo"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	afterDisable := slices.Clone(removed)
	mu.Unlock()
	if len(afterDisable) != 0 {
		t.Fatalf("Disable called OnModuleRemoved: %v", afterDisable)
	}
	if err := h.Remove("echo"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(removed, []string{"echo"}) {
		t.Fatalf("removed = %v; want [echo]", removed)
	}
	if _, ok, _ := h.cfg.Store.Get("echo"); ok {
		t.Fatal("the record is still there")
	}
}

// An installed module's delivery starts when its life serves.
func TestAddressDeliveryToAnInstalledModule(t *testing.T) {
	t.Parallel()
	var m *mail.Mail
	h := moduleHost(t, func(c *HostConfig) {
		m = c.Mail.(*mail.Mail)
		c.AddressMail = m
	})
	logPath := filepath.Join(testutil.ShortDir(t), "module.log")
	src := fakeModuleSource(t, "tickets", "1.0.0", logPath, nil)
	addAddressScheme(t, src)
	if err := m.AddAddress("tickets", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	out, err := m.Send(mail.Letter{From: "agent:alice", To: "ticket:a", Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installCoreModule(h, src); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "tickets", "running")
	waitLog(t, logPath, "deliver_"+out[0].ID)
	if !testutil.WaitFor(5*time.Second, func() bool {
		letters, err := m.Undelivered("tickets", 10)
		return err == nil && len(letters) == 0
	}) {
		t.Fatal("the delivered letter is still undelivered")
	}
}

// addAddressScheme gives the fake module at src the permission
// mail.addresses and the address scheme ticket.
func addAddressScheme(t *testing.T, src string) {
	t.Helper()
	path := filepath.Join(src, "module.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var mf map[string]any
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	mf["permissions"] = []string{modproto.PermMailAddresses}
	mf["mail"] = map[string]any{"address_schemes": []string{"ticket"}}
	raw, _ = json.Marshal(mf)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func serveAddressSocket(t *testing.T, sock string, handler http.HandlerFunc) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func TestAddressDeliveryDirectReply(t *testing.T) {
	t.Parallel()
	if addressDeliverTimeout != 10*time.Second || addressBatch != 50 {
		t.Fatalf("delivery timeout=%v, batch=%d", addressDeliverTimeout, addressBatch)
	}
	for _, kind := range []string{"redirect", "interrupted", "deadline", "cursor", "success"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newAddressFixture(t, nil)
			seqs := f.send(t, 2)
			if kind == "cursor" {
				// SQLite can report a successful UPDATE that changed no cursor.
				if _, err := f.h.cfg.Store.db.Exec(`CREATE TRIGGER skip_mark BEFORE UPDATE ON mail_address_cursors
					BEGIN SELECT RAISE(IGNORE); END`); err != nil {
					t.Fatal(err)
				}
			}
			var health, posts atomic.Int32
			serveAddressSocket(t, f.env.Socket, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					health.Add(1)
					return
				}
				posts.Add(1)
				switch kind {
				case "redirect":
					http.Redirect(w, r, "/health", http.StatusTemporaryRedirect)
				case "interrupted":
					w.Header().Set("Content-Length", "9")
					_, _ = w.Write([]byte("ok"))
				case "deadline":
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case "success", "cursor":
					w.WriteHeader(http.StatusNoContent)
				}
			})
			// Run exactly one pass, so a failed ACK can't hide behind a retry.
			f.h.cfg.AddressMail = nil
			if err := f.h.ServeEmbedded("tickets"); err != nil {
				t.Fatal(err)
			}
			f.h.cfg.AddressMail = f.mail
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			f.h.deliverAddressed(ctx, "tickets", nil)
			want := int32(1)
			if kind == "success" {
				seqs, want = nil, 2
			}
			if got := f.undelivered(t); !slices.Equal(got, seqs) || posts.Load() != want || health.Load() != 0 {
				t.Fatalf("posts=%d health=%d pending=%v, want posts=%d health=0 pending=%v", posts.Load(), health.Load(), got, want, seqs)
			}
			// The separate module: sink still accepts a successful redirect or
			// ignores a short response body.
			if kind == "redirect" || kind == "interrupted" {
				if err := NewClient(f.env.Socket).Deliver(t.Context(), mail.Letter{}); err != nil {
					t.Fatalf("legacy sink: %v", err)
				}
			}
		})
	}
}

type startupDelivery struct {
	retire func(string)
	marks  []int64
}

func (d *startupDelivery) Undelivered(name string, limit int) ([]mail.Letter, error) {
	d.retire("read")
	return []mail.Letter{{Seq: 1}, {Seq: 2}}, nil
}

func (d *startupDelivery) MarkDelivered(name string, seq int64) error {
	d.retire("mark")
	d.marks = append(d.marks, seq)
	return nil
}

func TestStartupDeliveryRetiredLife(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"read", "reply", "mark", "withdraw", "provider", "drain"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			box := &startupDelivery{}
			idle := make(chan struct{}, 1)
			h := moduleHost(t, func(cfg *HostConfig) {
				cfg.AddressMail = box
				cfg.AddressAfter = func(interval time.Duration) <-chan time.Time {
					if interval != 5*time.Second {
						t.Errorf("fallback = %v", interval)
					}
					idle <- struct{}{}
					return nil
				}
			})
			launch := testTasksLaunch(t)
			m := launch.Source.Manifest
			m.Mail.AddressSchemes = []string{"queue"}
			launch.CallService = func(_ context.Context, _, _ string, _, out any) error {
				return json.Unmarshal([]byte(`{"ready":true,"attempted":true}`), out)
			}
			h.supervised["tasks"] = &supervisedModule{source: launch.Source, provider: bundled.Tasks(launch.TaskConfig)}
			token, err := h.cfg.Tokens.Mint(Identity{Name: m.Name, Protocol: modproto.ProtocolV2})
			if err != nil {
				t.Fatal(err)
			}
			rp := &runningModule{ctx: t.Context(), state: "running", token: token}
			h.running[m.Name] = rp
			defer func() { h.mu.Lock(); delete(h.running, m.Name); h.mu.Unlock() }()
			// The same supervisor may use the same socket with a new token.
			next, err := h.cfg.Tokens.Mint(Identity{Name: m.Name, Protocol: modproto.ProtocolV2})
			if err != nil {
				t.Fatal(err)
			}
			defer h.cfg.Tokens.Revoke(next)
			defer h.cfg.Tokens.Revoke(token)
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			box.retire = func(where string) {
				switch {
				case stage == "drain" && where == "mark":
					entered <- struct{}{}
					<-release
				case stage == "withdraw" && where == "reply":
					h.withdraw(m.Name)
				case stage == "provider" && where == "reply":
					h.moduleMu.Lock()
					h.serving[m.Name] = &runningModule{manifest: m}
					h.moduleMu.Unlock()
				case stage == where:
					rp.mu.Lock()
					rp.token = next
					rp.mu.Unlock()
					h.cfg.Tokens.Revoke(token)
				}
			}
			var posts atomic.Int32
			serveAddressSocket(t, h.SocketPath(m.Name), func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				box.retire("reply")
				w.WriteHeader(http.StatusNoContent)
			})
			activate := h.supervisedActivation(rp, m, "")
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			select {
			case <-idle:
				if err := activate(false); err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("pass did not reach barrier")
			case <-entered:
				waitForCursorDrain(t, h, activate, unblock)
			}
			wantPosts := int32(1)
			var wantMarks []int64
			if stage == "read" {
				wantPosts = 0
			}
			if stage == "mark" || stage == "drain" {
				wantMarks = []int64{1} // The first write was already admitted.
			}
			if !slices.Equal(box.marks, wantMarks) || posts.Load() != wantPosts {
				t.Fatalf("posts=%d marks=%v, want posts=%d marks=%v", posts.Load(), box.marks, wantPosts, wantMarks)
			}
		})
	}
}

func waitForCursorDrain(t *testing.T, h *Host, activate func(bool) error, unblock func()) {
	t.Helper()
	if !h.moduleMu.TryLock() {
		t.Fatal("module lock held during cursor write")
	}
	ctx := h.supervised["tasks"].calls.ctx
	h.moduleMu.Unlock()
	stopped := make(chan error, 1)
	go func() { stopped <- activate(false) }()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("delivery not cancelled")
	}
	select {
	case <-stopped:
		t.Fatal("released socket during admitted cursor write")
	default:
	}
	unblock()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not join delivery")
	}
	h.addressMu.Lock()
	defer h.addressMu.Unlock()
	if len(h.addressWakes) != 0 {
		t.Fatal("a delivery loop survived withdrawal")
	}
}
