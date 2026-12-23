-- +goose Up
CREATE TABLE IF NOT EXISTS listener (
    id INTEGER PRIMARY KEY,
    addr TEXT
);
CREATE TABLE IF NOT EXISTS leases (
    agent TEXT,
    iteration TEXT,
    token TEXT UNIQUE,
    PRIMARY KEY (agent, iteration)
);
CREATE TABLE IF NOT EXISTS runs (
    token TEXT PRIMARY KEY,
    run TEXT
);
-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS revoke AFTER DELETE ON leases BEGIN
    DELETE FROM runs WHERE token = OLD.token;
END;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS ai_requests (
    agent TEXT,
    iteration TEXT,
    id INTEGER,
    metadata BLOB,
    PRIMARY KEY (agent, iteration, id)
);
CREATE TABLE IF NOT EXISTS audit_heads (
    agent TEXT,
    iteration TEXT,
    last INTEGER,
    PRIMARY KEY (agent, iteration)
);
-- Reindex must also restore a missing head when an upsert updates an existing request.
DROP TRIGGER IF EXISTS advance_head;
-- +goose StatementBegin
CREATE TRIGGER advance_head BEFORE INSERT ON ai_requests BEGIN
    INSERT INTO audit_heads VALUES (NEW.agent, NEW.iteration, NEW.id)
    ON CONFLICT (agent, iteration) DO UPDATE SET last = MAX(last, excluded.last);
END;
-- +goose StatementEnd

INSERT OR IGNORE INTO audit_heads
SELECT agent, iteration, MAX(id) FROM ai_requests GROUP BY agent, iteration;

CREATE TABLE IF NOT EXISTS usage (
    agent TEXT,
    iteration TEXT,
    requests INTEGER,
    input INTEGER,
    output INTEGER,
    nanos INTEGER,
    PRIMARY KEY (agent, iteration)
);
