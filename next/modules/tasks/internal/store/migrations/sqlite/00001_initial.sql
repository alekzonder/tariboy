-- +goose Up
CREATE TABLE queues (
    prefix TEXT PRIMARY KEY NOT NULL,
    model TEXT NOT NULL DEFAULT 'default' CHECK(model='default'),
    counter INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE owners (
    queue TEXT NOT NULL REFERENCES queues(prefix),
    name TEXT NOT NULL,
    instance TEXT NOT NULL,
    PRIMARY KEY (queue, instance)
);
CREATE TABLE statuses (
    status TEXT PRIMARY KEY NOT NULL,
    category TEXT NOT NULL,
    initial INTEGER NOT NULL DEFAULT 0
);
INSERT INTO statuses VALUES
    ('open','open',1), ('in_progress','active',0),
    ('waiting','waiting',0), ('waiting_subtasks','waiting',0),
    ('done','done',0), ('cancelled','cancelled',0);

CREATE TABLE tasks (
    id INTEGER PRIMARY KEY,
    key TEXT NOT NULL UNIQUE,
    queue TEXT NOT NULL REFERENCES queues(prefix),
    parent TEXT REFERENCES tasks(key),
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    assignee TEXT NOT NULL,
    instance TEXT NOT NULL,
    author TEXT NOT NULL,
    status TEXT NOT NULL REFERENCES statuses(status),
    rank INTEGER NOT NULL CHECK (rank BETWEEN 0 AND 3),
    importance INTEGER NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    created TEXT NOT NULL,
    updated TEXT NOT NULL
);
CREATE INDEX children ON tasks(parent);
CREATE INDEX ranked ON tasks(rank, importance DESC, created, id);
CREATE INDEX assignments ON tasks(instance, rank, importance DESC, created, id);
CREATE TABLE access (
    key TEXT NOT NULL REFERENCES tasks(key),
    name TEXT NOT NULL,
    instance TEXT NOT NULL,
    PRIMARY KEY (key, instance)
);
CREATE INDEX invited ON access(instance, key);
CREATE TABLE comments (
    id INTEGER PRIMARY KEY,
    key TEXT NOT NULL REFERENCES tasks(key),
    author TEXT NOT NULL,
    text TEXT NOT NULL,
    created TEXT NOT NULL
);
CREATE INDEX discussion ON comments(key, created, id);
CREATE TABLE requests (
    actor TEXT NOT NULL,
    request_id TEXT NOT NULL,
    body TEXT NOT NULL,
    result TEXT NOT NULL,
    PRIMARY KEY (actor, request_id)
);

CREATE TABLE waiting (
    key TEXT PRIMARY KEY NOT NULL REFERENCES tasks(key),
    cycle TEXT NOT NULL,
    ready INTEGER NOT NULL
);
CREATE TABLE goal_state (
    instance TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    data TEXT NOT NULL
);
CREATE TABLE deliveries (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL,
    key TEXT NOT NULL REFERENCES tasks(key),
    name TEXT NOT NULL,
    instance TEXT NOT NULL,
    subject TEXT NOT NULL,
    text TEXT NOT NULL,
    sent INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX pending ON deliveries(sent, instance);
