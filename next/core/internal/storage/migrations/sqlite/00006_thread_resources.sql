-- +goose Up
-- Empty run_id is the current selection. Each launch keeps its own snapshot.
CREATE TABLE thread_resources (
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    run_id TEXT NOT NULL,
    revision TEXT NOT NULL,
    resources BLOB NOT NULL,
    PRIMARY KEY (thread_id, run_id)
);
