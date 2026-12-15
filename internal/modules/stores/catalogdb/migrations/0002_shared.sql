-- An empty id marks a pre-file-catalog registration. A replacement with
-- the same name must not inherit the previous automatic build policy.
ALTER TABLE image_stores ADD COLUMN registration_id TEXT NOT NULL DEFAULT '';
ALTER TABLE image_stores ADD COLUMN source_kind TEXT NOT NULL DEFAULT '';
