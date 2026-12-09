-- 0087_task_event_cursor.sql -- where each event follower of Tasks stands in
-- the module event log (internal/modevents): the sequence number of the last
-- event it handled, by follower name. The follower "budget" reads
-- ai.limit.exhausted and pauses or blocks the task whose budget is spent.
CREATE TABLE task_event_cursor (
    name TEXT PRIMARY KEY,
    seq INTEGER NOT NULL
);
