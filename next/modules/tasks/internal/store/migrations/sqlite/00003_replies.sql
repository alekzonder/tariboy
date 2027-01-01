-- +goose Up
ALTER TABLE queues ADD COLUMN reply_mode TEXT NOT NULL DEFAULT 'semi'
    CHECK(reply_mode IN ('manual','semi','automatic'));
ALTER TABLE tasks ADD COLUMN return_status TEXT CHECK(return_status IN ('open','in_progress'));

CREATE TABLE reply_requests (
    key TEXT NOT NULL REFERENCES tasks(key),
    kind TEXT NOT NULL CHECK(kind IN ('agent','customer')),
    name TEXT NOT NULL,
    instance TEXT NOT NULL,
    recipient TEXT NOT NULL,
    comment_id INTEGER NOT NULL REFERENCES comments(id),
    created TEXT NOT NULL,
    PRIMARY KEY (key, instance)
);
CREATE INDEX requested ON reply_requests(recipient, key);
