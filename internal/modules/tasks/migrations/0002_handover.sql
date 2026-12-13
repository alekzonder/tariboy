-- A row records the local commit. The core confirms ownership separately.
CREATE TABLE handover_tables (
    table_name TEXT NOT NULL PRIMARY KEY,
    confirmed INTEGER NOT NULL DEFAULT 0 CHECK (confirmed IN (0, 1))
);

-- Local readiness commits with trigger installation and integrity checks.
CREATE TABLE handover_ready (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1)
);
