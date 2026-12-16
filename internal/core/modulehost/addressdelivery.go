package modulehost

import (
	"context"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
)

// Delivery of the letters to module addresses. A module that declares
// mail.address_schemes registers addresses through the module API; mail
// stores a letter to one closed, and one goroutine per running module hands
// the letters to the module's POST /deliver in seq order and moves the
// module's cursor after each complete, direct 2xx. A failed delivery stops
// the batch. The same letter is offered again after a wake or the fallback
// interval. Failed deliveries never dead-letter a letter or add attempts.
//
// The goroutine holds nothing while it calls the module: Undelivered returns
// a slice (its rows iterator is closed), no transaction is open and no host
// lock is held, because a module served inside the daemon writes to the same
// database (one write connection) while it handles /deliver. MarkDelivered
// runs only after the answer.

// addressBatch is how many letters one delivery pass reads.
const addressBatch = 50

// addressDeliverTimeout bounds one POST /deliver.
const addressDeliverTimeout = 10 * time.Second

// addressFallbackInterval is how often a waiting delivery goroutine retries
// without a wake.
const addressFallbackInterval = 5 * time.Second

// AddressMail is the slice of the mail service address delivery needs.
type AddressMail interface {
	// Undelivered returns, in seq order, at most limit letters to the
	// module's addresses past its cursor.
	Undelivered(module string, limit int) ([]mail.Letter, error)
	// MarkDelivered moves the module's cursor to seq; it never moves back.
	MarkDelivered(module string, seq int64) error
}

// WakeAddressDelivery tells every delivery goroutine that a letter to a
// module address may have arrived. The daemon calls it from the mail event
// hook for a recipient whose scheme is not one of the core's.
func (h *Host) WakeAddressDelivery() {
	h.addressMu.Lock()
	defer h.addressMu.Unlock()
	for ch := range h.addressWakes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// startAddressDelivery runs the delivery goroutine of module m until parent
// or the host's root context ends, or the returned stop is called. It does
// nothing, and returns a no-op stop, when the host has no
// AddressMail, m declares no address scheme or StopAll has begun. The
// goroutine delivers at once, then on every wake and at the latest every
// addressFallbackInterval.
func (h *Host) startAddressDelivery(parent context.Context, m Manifest) (stop func()) {
	if h.cfg.AddressMail == nil || len(m.Mail.AddressSchemes) == 0 {
		return func() {}
	}
	root, ok := h.track()
	if !ok {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	stopWithRoot := context.AfterFunc(root, cancel)
	go func() {
		defer h.wg.Done()
		defer stopWithRoot()
		h.runAddressDelivery(ctx, m.Name, nil)
	}()
	return cancel
}

// A supervised Tasks life runs this directly in its readiness goroutine.
// Joining that goroutine also joins the final delivery and cursor write.
func (h *Host) runAddressDelivery(ctx context.Context, name string, life <-chan struct{}) {
	wake := make(chan struct{}, 1)
	h.addressMu.Lock()
	h.addressWakes[wake] = struct{}{}
	h.addressMu.Unlock()
	defer func() {
		h.addressMu.Lock()
		delete(h.addressWakes, wake)
		h.addressMu.Unlock()
	}()
	for {
		for ctx.Err() == nil && h.deliverAddressed(ctx, name, life) {
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-h.cfg.AddressAfter(addressFallbackInterval):
		}
	}
}

// deliverAddressed runs one delivery pass for module name: it reads a batch
// and delivers it in order, moving the cursor after each accepted letter. It
// reports whether a full batch went through, so more may be waiting. A
// module that is not running gets nothing.
func (h *Host) deliverAddressed(ctx context.Context, name string, life <-chan struct{}) bool {
	sock, err := h.socketIfRunning(name)
	if err != nil {
		return false
	}
	letters, err := h.cfg.AddressMail.Undelivered(name, addressBatch)
	if err != nil {
		h.cfg.Log.Warn("module address delivery: read", "module", name, "err", err)
		return false
	}
	client := NewClientWithTimeout(sock, addressDeliverTimeout)
	for _, l := range letters {
		if !h.admitAddressDelivery(ctx, name, life) {
			return false
		}
		dctx, cancel := context.WithTimeout(ctx, addressDeliverTimeout)
		err := client.deliver(dctx, l, true)
		admitted := err == nil && h.admitAddressDelivery(dctx, name, life)
		cancel()
		if err != nil {
			h.cfg.Log.Warn("module address delivery failed; retrying later", "module", name, "letter", l.ID, "err", err)
			return false
		}
		if !admitted {
			return false
		}
		if err := h.cfg.AddressMail.MarkDelivered(name, l.Seq); err != nil {
			h.cfg.Log.Warn("module address delivery: cursor not moved", "module", name, "letter", l.ID, "err", err)
			return false
		}
	}
	return len(letters) == addressBatch
}

// The supervisor joins the readiness goroutine before reusing its socket.
// That also drains an admitted cursor write without holding moduleMu over SQL.
func (h *Host) admitAddressDelivery(ctx context.Context, name string, life <-chan struct{}) bool {
	if p := h.supervised[name]; p != nil && p.provider.Probe != nil {
		h.moduleMu.Lock()
		defer h.moduleMu.Unlock()
		c := h.currentCallsLocked(name)
		if c == nil || c.life != life || c.ctx.Err() != nil {
			return false
		}
	}
	return ctx.Err() == nil
}
