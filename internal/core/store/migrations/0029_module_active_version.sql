CREATE TABLE module_active_versions (
    name TEXT PRIMARY KEY REFERENCES modules(name) ON DELETE CASCADE,
    version TEXT NOT NULL
);

INSERT INTO module_active_versions(name, version)
SELECT name, version FROM modules WHERE version <> '';
