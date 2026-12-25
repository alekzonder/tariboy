-- +goose Up
-- NULL identifies an embedded host's legacy, key-based lease.
ALTER TABLE leases ADD COLUMN routes TEXT;
