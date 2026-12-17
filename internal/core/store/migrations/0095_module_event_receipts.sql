-- Receipts outlive log retention and module upgrades.
CREATE TABLE module_event_receipts (
    publisher TEXT NOT NULL,
    event_id TEXT NOT NULL,
    digest BLOB NOT NULL,
    seq INTEGER NOT NULL UNIQUE,
    version INTEGER NOT NULL,
    PRIMARY KEY (publisher, event_id)
);
