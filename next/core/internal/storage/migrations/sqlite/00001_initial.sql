-- +goose Up
-- Format 2 databases can already contain any of these tables.
CREATE TABLE IF NOT EXISTS agents (
    name TEXT PRIMARY KEY,
    config BLOB,
    instance TEXT
);

CREATE TABLE IF NOT EXISTS active_grants (
    name TEXT PRIMARY KEY,
    grants BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS iterations (
    id TEXT PRIMARY KEY,
    agent TEXT NOT NULL,
    running BOOLEAN NOT NULL,
    data BLOB NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS one_iteration ON iterations(agent) WHERE running;
CREATE INDEX IF NOT EXISTS history ON iterations(agent);

CREATE TABLE IF NOT EXISTS threads (
    id TEXT PRIMARY KEY,
    cwd TEXT NOT NULL,
    run TEXT NOT NULL,
    metadata BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    data BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS event_cursors (
    consumer TEXT PRIMARY KEY,
    ack INTEGER NOT NULL,
    offered INTEGER NOT NULL,
    reset BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS modules (
    name TEXT PRIMARY KEY,
    manifest BLOB NOT NULL,
    digest BLOB NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT FALSE
);
