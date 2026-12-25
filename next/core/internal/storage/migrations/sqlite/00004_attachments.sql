-- +goose Up
-- A NULL thread marks the batch for cleanup without releasing its quota early.
CREATE TABLE attachments (
    id TEXT PRIMARY KEY,
    thread_id TEXT REFERENCES threads(id) ON DELETE SET NULL,
    principal_id TEXT NOT NULL,
    cwd TEXT NOT NULL,
    size INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('uploading','ready','pinned')),
    files BLOB NOT NULL
);
CREATE INDEX attachments_thread ON attachments(thread_id);
