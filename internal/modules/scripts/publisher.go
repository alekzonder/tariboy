package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// SenderScripts is the sender of every script result letter.
const SenderScripts = "system:scripts"

// KindResult is the kind of every script result letter; the manifest
// declares it.
const KindResult = "script.result"

// publishBatch is how many due results one flush sends at most.
const publishBatch = 100

// Publisher sends the durable script results of the outbox to the agents'
// mailboxes, as letters from system:scripts, through the core.
type Publisher struct {
	store *Store
	core  modkit.Core
	clock func() time.Time
	log   *slog.Logger
	wake  chan struct{}
}

// NewPublisher returns a publisher of the store's outbox. A nil clock means
// time.Now, a nil log slog.Default().
func NewPublisher(store *Store, core modkit.Core, clock func() time.Time, log *slog.Logger) *Publisher {
	if clock == nil {
		clock = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{store: store, core: core, clock: clock, log: log, wake: make(chan struct{}, 1)}
}

// Wake makes Run flush now rather than on its next tick.
func (p *Publisher) Wake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Flush sends every due result once. A send the core refuses counts as an
// attempt and backs the row off; an unreachable core ends the flush without
// touching the row, so the next flush tries again.
func (p *Publisher) Flush(ctx context.Context) error {
	now := p.clock().UTC()
	pending, err := p.store.DueResults(ctx, now, publishBatch)
	if err != nil {
		return err
	}
	for _, row := range pending {
		data := map[string]any{}
		if err := json.Unmarshal([]byte(row.Payload), &data); err != nil {
			return fmt.Errorf("decode script result %s: %w", row.RunID, err)
		}
		// A request: the agent reports what it did with the result.
		_, publishErr := p.core.SendMail(ctx, modproto.MailSendRequest{
			IdempotencyKey: row.IdempotencyKey,
			From:           SenderScripts,
			To:             "agent:" + row.Agent,
			Subject:        resultSubject(data),
			Kind:           KindResult,
			Text:           resultText(data),
			Data:           data,
		})
		if modkit.IsUnreachable(publishErr) {
			// Not an attempt: the core is down or not yet listening.
			p.log.Warn("script result send deferred: core unreachable", "run", row.RunID, "err", publishErr)
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if publishErr != nil && !storedDead(publishErr) {
			attempts := row.Attempts + 1
			delay := time.Second * time.Duration(1<<min(attempts, 8))
			if err := p.store.MarkResultFailed(ctx, row.IdempotencyKey, attempts, now.Add(delay), publishErr.Error()); err != nil {
				return err
			}
			p.log.Warn("script result send failed", "run", row.RunID, "attempts", attempts, "err", publishErr)
			continue
		}
		// The core keeps the letter under the idempotency key, which has no
		// module prefix; SendMail returns no letter id, so the key is the
		// reference.
		if err := p.store.MarkResultPublished(ctx, row.IdempotencyKey, now, row.IdempotencyKey); err != nil {
			return err
		}
	}
	return nil
}

// storedDead reports whether the core stored the letter dead because the
// recipient's inbox is full. The daemon's mail service returned such a letter
// without an error, so the result counts as published, as it always did.
func storedDead(err error) bool {
	var ce *modkit.CoreError
	return errors.As(err, &ce) && ce.Status == http.StatusConflict && ce.Code == "inbox_full"
}

func resultSubject(data map[string]any) string {
	name, _ := data["name"].(string)
	status, _ := data["status"].(string)
	return fmt.Sprintf("Script %s %s", name, status)
}

func resultText(data map[string]any) string {
	name, _ := data["name"].(string)
	status, _ := data["status"].(string)
	runID, _ := data["run_id"].(string)
	logPath, _ := data["log_path"].(string)
	if exit, ok := data["exit_code"].(float64); ok {
		return fmt.Sprintf("Script %q run %s finished %s with exit code %d. Log path: %s", name, runID, status, int(exit), logPath)
	}
	return fmt.Sprintf("Script %q run %s finished %s. Log path: %s", name, runID, status, logPath)
}

// Run flushes at start, on every Wake and every second until ctx ends.
func (p *Publisher) Run(ctx context.Context) {
	if err := p.Flush(ctx); err != nil {
		p.log.Warn("script result outbox initial flush failed", "err", err)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		case <-ticker.C:
		}
		if err := p.Flush(ctx); err != nil {
			p.log.Warn("script result outbox flush failed", "err", err)
		}
	}
}
