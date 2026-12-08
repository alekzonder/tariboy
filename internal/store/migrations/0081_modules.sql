-- 0081_modules.sql -- the module platform: a durable event log that modules
-- read with a cursor, the handover bookkeeping of legacy tables, tombstones of
-- removed plugins, and a flag for plugins shipped with tariboy. module_events
-- is not the audit table events; it has an agent column but is not deleted with
-- the agent, because agent.removed lives there.
CREATE TABLE module_events (
	seq   INTEGER PRIMARY KEY AUTOINCREMENT,
	type  TEXT NOT NULL,
	agent TEXT NOT NULL DEFAULT '',
	ts    TEXT NOT NULL,
	data  TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX module_events_type ON module_events(type, seq);
CREATE INDEX module_events_ts ON module_events(ts);

CREATE TABLE module_handover (
	table_name TEXT PRIMARY KEY,
	module     TEXT NOT NULL,
	done_at    TEXT NOT NULL
);

CREATE TABLE plugin_tombstones (
	name       TEXT PRIMARY KEY,
	removed_at TEXT NOT NULL
);

ALTER TABLE plugins ADD COLUMN bundled INTEGER NOT NULL DEFAULT 0;
