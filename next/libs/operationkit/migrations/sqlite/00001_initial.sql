-- +goose Up
CREATE TABLE IF NOT EXISTS operations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT,
    title TEXT,
    initiator TEXT,
    executor TEXT,
    request_id TEXT,
    status TEXT,
    stage TEXT DEFAULT '',
    seq INTEGER DEFAULT 0,
    created INTEGER,
    started INTEGER DEFAULT 0,
    finished INTEGER DEFAULT 0,
    result BLOB,
    diagnostic BLOB,
    issue TEXT DEFAULT '',
    events INTEGER DEFAULT 0,
    output INTEGER DEFAULT 0,
    dir_id TEXT DEFAULT '',
    events_id TEXT DEFAULT '',
    output_id TEXT DEFAULT ''
);
