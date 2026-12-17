-- An empty module denotes an explicit host-wide shutdown, even before installation.
CREATE TABLE module_disabled_periods (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    module TEXT NOT NULL,
    disabled_at TEXT NOT NULL,
    enabled_at TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX module_disabled_open ON module_disabled_periods(module) WHERE enabled_at='';

-- Receipts outlive their letters, iterations and issuing process.
CREATE TABLE module_effects (
    publisher TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    effect TEXT NOT NULL,
    occurrence TEXT NOT NULL,
    digest TEXT NOT NULL,
    PRIMARY KEY (publisher, incarnation, effect, occurrence)
) WITHOUT ROWID;
