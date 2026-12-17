-- Cover AI spend by task key for task budgets.
CREATE INDEX idx_ai_requests_task_cost ON ai_requests(task_id, cost_usd);
