-- +goose Up
-- Manual uploads may predate the first thread. Only batches with both
-- destinations NULL are now eligible for removal.
CREATE UNIQUE INDEX agents_instance ON agents(instance);
ALTER TABLE attachments ADD COLUMN agent_instance TEXT REFERENCES agents(instance) ON DELETE SET NULL;
