package tasks

import (
	"context"
	"strings"
)

// A task queue is a mail address of the module tasks: queue:<prefix>. The
// core accepts a letter to it because Tasks registered it, stores the letter
// and delivers it to the module, which applies the queue's triggers
// (DeliverQueueLetter). A queue is registered right after the transaction
// that creates it commits; a registration that fails leaves the queue
// created and the addresses stale, and the notification worker's next pass
// registers every queue again (RepairQueueAddresses). The worker also
// registers every queue once when it starts (SyncQueueAddresses).

// queueAddressPrefix is the scheme of a queue's address with its colon.
const queueAddressPrefix = "queue:"

// queueAddress is the mail address of the queue prefix.
func queueAddress(prefix string) string { return queueAddressPrefix + prefix }

// registerQueueAddress registers the address of the queue prefix after the
// transaction that created it committed; it holds no transaction. A failure
// is logged and marks the addresses stale; it never fails the command.
func (s *core) registerQueueAddress(ctx context.Context, prefix string) {
	s.queueAddressesMu.Lock()
	defer s.queueAddressesMu.Unlock()
	callCtx, cancel := MailContext(context.WithoutCancel(ctx))
	err := s.mailroom().AddMailAddress(callCtx, queueAddress(prefix))
	cancel()
	if err == nil {
		return
	}
	s.queueAddressesStale.Store(true)
	if MailUnreachable(err) {
		s.logger().Info("queue address not registered yet: the core is not listening", "queue", prefix)
		return
	}
	s.logger().Warn("register queue address", "queue", prefix, "err", mailErrorText(err))
}

// SyncQueueAddresses registers queue:<prefix> for every queue, as the only
// addresses of the module. It reads the queues and closes the iterator
// before it calls the core. On an error the addresses stay stale, so the
// next RepairQueueAddresses tries again.
func (s *TaskService) SyncQueueAddresses(ctx context.Context) error {
	s.queueAddressesMu.Lock()
	defer s.queueAddressesMu.Unlock()
	// The lock keeps every registration out until this sync ends; a failure
	// below marks the addresses stale again.
	s.queueAddressesStale.Store(false)
	addresses, err := s.queueAddresses(ctx)
	if err == nil {
		callCtx, cancel := MailContext(ctx)
		err = s.mailroom().SetMailAddresses(callCtx, addresses)
		cancel()
	}
	if err != nil {
		s.queueAddressesStale.Store(true)
	}
	return err
}

// RepairQueueAddresses runs SyncQueueAddresses when a registration failed
// since the last sync that succeeded; otherwise it calls nothing. The
// notification worker runs it on every pass.
func (s *TaskService) RepairQueueAddresses(ctx context.Context) error {
	if !s.queueAddressesStale.Load() {
		return nil
	}
	return s.SyncQueueAddresses(ctx)
}

// queueAddresses reads the address of every queue.
func (s *TaskService) queueAddresses(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT prefix FROM task_queues ORDER BY prefix`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	addresses := []string{}
	for rows.Next() {
		var prefix string
		if err := rows.Scan(&prefix); err != nil {
			return nil, err
		}
		addresses = append(addresses, queueAddress(prefix))
	}
	return addresses, rows.Err()
}

// queueOfAddress is the queue prefix of the address to, and whether to is a
// queue's address.
func queueOfAddress(to string) (string, bool) {
	prefix, ok := strings.CutPrefix(to, queueAddressPrefix)
	return prefix, ok && prefix != ""
}
