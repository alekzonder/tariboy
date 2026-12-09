-- 0082_task_mail_close_outbox.sql -- closes of letters Tasks decided inside a
-- task transaction. The notification worker runs each through the module API
-- (POST mail/close) after the commit and deletes the row when the call
-- succeeds; a failed call backs off. Tasks never closes a letter with SQL on
-- the mail table.
CREATE TABLE task_mail_close_outbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    request TEXT NOT NULL,            -- JSON of modproto.MailCloseRequest
    created_at TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT NOT NULL,
    last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_task_mail_close_outbox_due ON task_mail_close_outbox(next_attempt_at, id);
