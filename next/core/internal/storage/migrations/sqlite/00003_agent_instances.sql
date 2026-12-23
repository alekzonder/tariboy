-- +goose Up
UPDATE agents SET instance = hex(randomblob(16)) WHERE instance IS NULL;

-- Older writers omit instance even after the schema has been upgraded.
-- +goose StatementBegin
CREATE TRIGGER assign_agent_instance AFTER INSERT ON agents
WHEN NEW.instance IS NULL
BEGIN
    UPDATE agents SET instance = hex(randomblob(16)) WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
