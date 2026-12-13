-- Issued only when installing a verified Tasks sibling. Upgrades keep the ID.
ALTER TABLE plugins ADD COLUMN installation_id TEXT NOT NULL DEFAULT '';
