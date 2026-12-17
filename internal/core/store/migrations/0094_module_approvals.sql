CREATE TABLE module_approvals (
    name TEXT PRIMARY KEY,
    version TEXT NOT NULL,
    manifest_sha256 TEXT NOT NULL,
    grants TEXT NOT NULL
);
