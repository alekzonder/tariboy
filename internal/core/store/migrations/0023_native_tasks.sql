-- Existing Bus messages gain a stable producer key so an outbox retry after a
-- crash cannot create a second immutable message or duplicate deliveries.
ALTER TABLE messages ADD COLUMN idempotency_key TEXT;
CREATE UNIQUE INDEX idx_messages_idempotency
    ON messages(idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
