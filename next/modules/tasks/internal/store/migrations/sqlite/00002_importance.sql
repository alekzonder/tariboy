-- +goose Up
DROP INDEX ranked;
DROP INDEX assignments;
CREATE INDEX ranked ON tasks(rank, importance, created, id);
CREATE INDEX assignments ON tasks(instance, rank, importance, created, id);
