-- +goose Up
CREATE TABLE IF NOT EXISTS mail_letters (
    id INTEGER PRIMARY KEY,
    root INTEGER,
    parent INTEGER NOT NULL,
    sender TEXT NOT NULL,
    recipient TEXT NOT NULL,
    subject TEXT NOT NULL,
    body TEXT NOT NULL,
    kind TEXT NOT NULL,
    status TEXT NOT NULL,
    is_read INTEGER NOT NULL DEFAULT 0,
    created INTEGER NOT NULL,
    deadline INTEGER,
    dedup TEXT,
    iteration_id TEXT NOT NULL,
    UNIQUE(sender, recipient, dedup)
);
CREATE INDEX IF NOT EXISTS mail_inbox ON mail_letters(recipient, id);
CREATE INDEX IF NOT EXISTS mail_sent ON mail_letters(sender, id);
CREATE INDEX IF NOT EXISTS mail_thread ON mail_letters(coalesce(root, id));
CREATE INDEX IF NOT EXISTS mail_open ON mail_letters(recipient, id)
    WHERE status='pending' OR (status='notice' AND is_read=0);
CREATE INDEX IF NOT EXISTS mail_due ON mail_letters(deadline) WHERE status='pending';

CREATE TABLE IF NOT EXISTS mail_outbox (letter INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS mail_delivery (
    letter INTEGER PRIMARY KEY,
    run TEXT NOT NULL,
    attempts INTEGER NOT NULL,
    failures INTEGER NOT NULL DEFAULT 0,
    retry INTEGER
);
CREATE INDEX IF NOT EXISTS mail_run ON mail_delivery(run, letter);
