CREATE TABLE task_agent_goals (
    agent TEXT PRIMARY KEY,
    current_task_key TEXT NOT NULL DEFAULT '',
    last_delivery_at TEXT NOT NULL DEFAULT ''
);

INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at)
SELECT name, current_goal_task_key, last_goal_delivery_at FROM agents;
