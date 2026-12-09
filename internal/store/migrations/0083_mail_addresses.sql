-- 0083_mail_addresses.sql -- recipients a module registers. A module declares
-- address schemes (mail.address_schemes) and registers addresses
-- <scheme>:<name> of them through the module API; mail accepts a letter to a
-- registered address, stores it closed, and the plugin host delivers it to
-- the module's POST /deliver in seq order. delivered_seq is the module's
-- cursor: the highest seq it has received. It is created at the current
-- position with the module's first address and never moves back.
CREATE TABLE mail_addresses (
    address TEXT PRIMARY KEY,
    module TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_mail_addresses_module ON mail_addresses(module);
CREATE TABLE mail_address_cursors (
    module TEXT PRIMARY KEY,
    delivered_seq INTEGER NOT NULL
);
