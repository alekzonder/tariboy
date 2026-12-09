-- 0085_task_outbox_question_index.sql -- the task.question notifications of a
-- task, by the task key of their data. An answer, an outcome or a dismissal
-- looks up the questions asked on its task inside the task transaction
-- (tasks.questionRowsTx); without this index that read scans the whole
-- outbox, whose rows live as long as their task.
CREATE INDEX idx_task_outbox_question_task
    ON task_notification_outbox(json_extract(data, '$.task_key'))
    WHERE message_type = 'task.question';
