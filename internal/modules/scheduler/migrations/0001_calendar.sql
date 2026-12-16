CREATE TABLE schedules (
    agent TEXT NOT NULL CHECK(agent <> ''),
    incarnation TEXT NOT NULL CHECK(incarnation <> ''),
    id TEXT NOT NULL PRIMARY KEY CHECK(id <> ''),
    kind TEXT NOT NULL CHECK(kind IN ('oneshot','cron')),
    spec TEXT NOT NULL,
    recipient TEXT NOT NULL,
    message_template TEXT NOT NULL,
    next_fire_at TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
    created_at TEXT NOT NULL
) STRICT;
CREATE INDEX schedules_owner ON schedules(agent, incarnation, created_at, id);
CREATE INDEX schedules_due ON schedules(enabled, next_fire_at, id);

CREATE TABLE counters (prefix TEXT PRIMARY KEY, seq INTEGER NOT NULL) STRICT;

CREATE TABLE rules (
    agent TEXT NOT NULL CHECK(agent <> ''),
    incarnation TEXT NOT NULL CHECK(incarnation <> ''),
    spec TEXT NOT NULL,
    revision TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))),
    PRIMARY KEY (agent, incarnation)
) STRICT;

CREATE TABLE handover (name TEXT PRIMARY KEY) STRICT;
