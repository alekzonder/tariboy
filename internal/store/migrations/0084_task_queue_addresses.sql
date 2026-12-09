-- 0084_task_queue_addresses.sql -- a task queue becomes an address of the
-- core module tasks: mail accepts a letter to queue:<prefix> because the
-- module registered it, and the plugin host delivers the letter to the
-- module. This one-time seed registers the queues that exist and starts the
-- module's delivery cursor at the ingress cursor the task service kept, so a
-- letter it had applied is not delivered again and one it had not is. The
-- module registers every queue again when it starts; the ingress cursor
-- column is no longer written and stays until the task tables move.
INSERT OR IGNORE INTO mail_addresses(address, module, created_at)
    SELECT 'queue:' || prefix, 'tasks', created_at FROM task_queues;
INSERT OR IGNORE INTO mail_address_cursors(module, delivered_seq)
    SELECT 'tasks', last_message_sequence FROM task_workflow_ingress_state WHERE singleton = 1;
