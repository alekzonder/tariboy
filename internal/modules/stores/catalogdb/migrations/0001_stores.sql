CREATE TABLE image_stores (
  name                  TEXT PRIMARY KEY,
  source                TEXT NOT NULL,
  auto_interval_minutes INTEGER NOT NULL DEFAULT 0,
  auto_images           TEXT NOT NULL DEFAULT '',
  auto_last_run_at      INTEGER NOT NULL DEFAULT 0,
  auto_results          TEXT NOT NULL DEFAULT '[]',
  ref                   TEXT NOT NULL DEFAULT ''
);
