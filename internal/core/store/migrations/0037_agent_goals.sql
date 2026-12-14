ALTER TABLE agents ADD COLUMN goal_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE agents ADD COLUMN goal_wait_customer_timeout_s INTEGER NOT NULL DEFAULT 300 CHECK(goal_wait_customer_timeout_s > 0);
ALTER TABLE agents ADD COLUMN current_goal_task_key TEXT NOT NULL DEFAULT '';
