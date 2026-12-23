-- +goose Up
-- Existing version-1 auth databases already have these tables.
CREATE TABLE IF NOT EXISTS settings (
    version INTEGER PRIMARY KEY CHECK(version=1),
    root BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    login TEXT UNIQUE NOT NULL,
    salt BLOB NOT NULL,
    argon2id_v1 BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS certs (
    id TEXT PRIMARY KEY,
    owner TEXT REFERENCES users ON DELETE SET NULL,
    name TEXT NOT NULL,
    fingerprint BLOB UNIQUE NOT NULL,
    serial TEXT,
    issuer TEXT,
    created INTEGER,
    expires INTEGER,
    revoked INTEGER,
    builtin INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS active_names ON certs(owner,name) WHERE revoked IS NULL;
CREATE TABLE IF NOT EXISTS credentials (
    id TEXT PRIMARY KEY,
    owner TEXT NOT NULL REFERENCES users ON DELETE CASCADE,
    name TEXT NOT NULL,
    session INTEGER NOT NULL,
    hash BLOB UNIQUE NOT NULL,
    created INTEGER,
    touched INTEGER,
    expires INTEGER,
    revoked INTEGER
);
