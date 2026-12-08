-- Agent scripts module database. The three script tables have the shape of the
-- daemon tables after core migration 0052, with these documented differences:
-- no quiet_exit column (dead since 0052), and no foreign key to a daemon table
-- (script_runs keeps its foreign key to scripts, a table of this database).
-- meta holds the handover marks (handover:<table>) and the event cursor.

CREATE TABLE scripts (
    id               TEXT PRIMARY KEY,
    agent            TEXT NOT NULL,
    name             TEXT NOT NULL,
    description      TEXT NOT NULL,
    command          TEXT NOT NULL,
    mode             TEXT NOT NULL CHECK(mode IN ('once', 'every')),
    interval_seconds INTEGER,
    state            TEXT NOT NULL CHECK(state IN ('active', 'completed', 'cancelled')),
    created_at       TEXT NOT NULL,
    next_run_at      TEXT,
    CHECK(
        (mode = 'once' AND interval_seconds IS NULL) OR
        (mode = 'every' AND interval_seconds > 0)
    )
);

CREATE TABLE script_runs (
    id          TEXT PRIMARY KEY,
    script_id   TEXT NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
    agent       TEXT NOT NULL,
    status      TEXT NOT NULL CHECK(status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled', 'timed_out', 'interrupted')),
    cancel_requested INTEGER NOT NULL DEFAULT 0 CHECK(cancel_requested IN (0, 1)),
    pid         INTEGER,
    exit_code   INTEGER,
    created_at  TEXT NOT NULL,
    started_at  TEXT,
    finished_at TEXT,
    log_path    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE script_result_outbox (
    idempotency_key TEXT PRIMARY KEY,
    script_id       TEXT NOT NULL,
    run_id          TEXT NOT NULL UNIQUE,
    agent           TEXT NOT NULL,
    payload         TEXT NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0 CHECK(attempts >= 0),
    next_attempt_at TEXT NOT NULL,
    published_at    TEXT NOT NULL DEFAULT '',
    message_id      TEXT NOT NULL DEFAULT '',
    last_error      TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_scripts_agent_created
    ON scripts(agent, created_at DESC, id DESC);
CREATE INDEX idx_scripts_due
    ON scripts(state, next_run_at);
CREATE INDEX idx_script_runs_script_created
    ON script_runs(script_id, created_at DESC, id DESC);
CREATE INDEX idx_script_runs_agent_created
    ON script_runs(agent, created_at DESC, id DESC);
CREATE UNIQUE INDEX idx_script_runs_one_active
    ON script_runs(script_id)
    WHERE status IN ('pending', 'running');
CREATE INDEX idx_script_result_outbox_due
    ON script_result_outbox(published_at, next_attempt_at, idempotency_key);

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
