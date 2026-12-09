-- 0088_task_idle_last_iteration.sql -- the id of the last iteration the visit
-- counted as idle, so the end of one iteration delivered again (the event
-- iteration.finished read twice) counts once. '' before the first count.
ALTER TABLE task_status_visits ADD COLUMN idle_last_iteration TEXT NOT NULL DEFAULT '';
