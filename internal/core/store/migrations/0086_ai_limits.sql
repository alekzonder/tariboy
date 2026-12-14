-- 0086_ai_limits.sql -- spending limits a module registers in the core. A
-- limit caps the summed ai_requests.cost_usd of the requests whose label
-- (task_id or epic_id) is one of its values; the AI proxy refuses a request
-- whose label value is in an exhausted limit. A module replaces its whole set
-- at once (internal/ailimits). n_values orders the limits of a value from the
-- narrowest; digest is the hash of the sorted values, so an unchanged limit is
-- not rewritten.
CREATE TABLE ai_limits (
    module TEXT NOT NULL,
    id TEXT NOT NULL,
    label TEXT NOT NULL,
    limit_usd REAL NOT NULL,
    message TEXT NOT NULL,
    scope TEXT NOT NULL,
    n_values INTEGER NOT NULL,
    digest TEXT NOT NULL,
    PRIMARY KEY (module, id)
);
CREATE TABLE ai_limit_values (
    module TEXT NOT NULL,
    limit_id TEXT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (module, limit_id, value)
) WITHOUT ROWID;
CREATE INDEX idx_ai_limit_values_value ON ai_limit_values(value);
