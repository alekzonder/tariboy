-- +goose Up
ALTER TABLE threads ADD COLUMN archived_at TEXT;
CREATE INDEX threads_archive ON threads(archived_at DESC, id);
