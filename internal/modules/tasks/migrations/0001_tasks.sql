-- Private Tasks schema in dependency order.
-- Keep the core DDL verbatim except for the external pool member reference.
CREATE TABLE installation (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    id TEXT NOT NULL CHECK (length(id) > 0)
) STRICT;

CREATE TABLE task_queues (
    prefix            TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    responsible_agent TEXT NOT NULL DEFAULT '',
    next_number       INTEGER NOT NULL DEFAULT 1 CHECK (next_number > 0),
    revision          INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

CREATE TABLE task_workflow_images (
    digest   TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    version  TEXT NOT NULL,
    manifest TEXT NOT NULL,
    built_at TEXT NOT NULL
);

CREATE TABLE task_workflow_versions (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL,
    version      INTEGER NOT NULL CHECK (version > 0),
    definition   TEXT NOT NULL,
    state        TEXT NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'published')),
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    published_at TEXT NOT NULL DEFAULT '',
    UNIQUE (name, version)
);

CREATE TABLE task_legacy_keys_migrated (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    migrated_at TEXT NOT NULL
);

-- Private stores use random task keys from creation. Tell the shared
-- runtime to leave even all-digit suffixes alone.
INSERT INTO task_legacy_keys_migrated(id, migrated_at)
VALUES (1, strftime('%Y-%m-%dT%H:%M:%f000000Z','now'));

CREATE TABLE task_workflow_ingress_state (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    last_message_sequence INTEGER NOT NULL DEFAULT 0 CHECK (last_message_sequence >= 0)
);

CREATE TABLE task_reminders (
    agent       TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    activity_at TEXT NOT NULL,
    sent_at     TEXT NOT NULL
);

CREATE TABLE task_agent_goals (
    agent TEXT PRIMARY KEY,
    current_task_key TEXT NOT NULL DEFAULT '',
    last_delivery_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_event_cursor (
    name TEXT PRIMARY KEY,
    seq INTEGER NOT NULL
);

CREATE TABLE task_idempotency (
    actor           TEXT NOT NULL,
    action          TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    response        TEXT NOT NULL,
    created_at      TEXT NOT NULL,
    PRIMARY KEY (actor, action, idempotency_key)
);

CREATE TABLE task_mail_close_outbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    request TEXT NOT NULL,            -- JSON of modproto.MailCloseRequest
    created_at TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT NOT NULL,
    last_error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_queue_owners (
    queue_prefix TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE RESTRICT,
    agent        TEXT NOT NULL,
    PRIMARY KEY (queue_prefix, agent)
);

CREATE TABLE task_agent_pools (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    queue_prefix TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE RESTRICT,
    name         TEXT NOT NULL,
    revision     INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    UNIQUE (queue_prefix, name)
);

CREATE TABLE task_agent_pool_members (
    pool_id  INTEGER NOT NULL REFERENCES task_agent_pools(id) ON DELETE RESTRICT,
    agent    TEXT NOT NULL,
    position INTEGER NOT NULL CHECK (position >= 0),
    PRIMARY KEY (pool_id, agent),
    UNIQUE (pool_id, position)
);

CREATE TABLE task_queue_workflow_triggers (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    queue_prefix TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE RESTRICT,
    pattern      TEXT NOT NULL,
    correlation_key TEXT NOT NULL DEFAULT '',
    action       TEXT NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by   TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
, created_after_sequence INTEGER NOT NULL DEFAULT 0, activation_sequence_set INTEGER NOT NULL DEFAULT 0 CHECK (activation_sequence_set IN (0, 1)));

CREATE TABLE trigger_delivery (
    trigger_id INTEGER PRIMARY KEY REFERENCES task_queue_workflow_triggers(id) ON DELETE CASCADE,
    last_applied_seq INTEGER NOT NULL CHECK (last_applied_seq > 0)
) STRICT;

CREATE TABLE task_queue_workflows (
    queue_prefix     TEXT PRIMARY KEY REFERENCES task_queues(prefix) ON DELETE CASCADE,
    workflow_digest  TEXT NOT NULL REFERENCES task_workflow_images(digest) ON DELETE RESTRICT,
    revision         INTEGER NOT NULL DEFAULT 1,
    updated_at       TEXT NOT NULL
, workflow_tag TEXT NOT NULL DEFAULT '');

CREATE TABLE task_queue_secrets (
    queue_prefix TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE CASCADE,
    key          TEXT NOT NULL,
    value        TEXT NOT NULL,
    updated_at   TEXT NOT NULL, secret INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (queue_prefix, key)
);

CREATE TABLE task_queue_source_runs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    queue_prefix    TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE CASCADE,
    source          TEXT NOT NULL,
    script          TEXT NOT NULL,
    workflow_digest TEXT NOT NULL,
    state           TEXT NOT NULL CHECK(state IN ('running','finished','interrupted','cancelled')),
    verdict         TEXT NOT NULL DEFAULT '',
    exit_code       INTEGER,
    message         TEXT NOT NULL DEFAULT '',
    tasks_created   INTEGER NOT NULL DEFAULT 0,
    pid             INTEGER,
    started_at      TEXT NOT NULL,
    finished_at     TEXT NOT NULL DEFAULT '',
    log_path        TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_queue_source_items (
    queue_prefix TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE CASCADE,
    source       TEXT NOT NULL,
    item_key     TEXT NOT NULL,
    task_key     TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    PRIMARY KEY (queue_prefix, source, item_key)
);

CREATE TABLE "tasks" (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    task_key            TEXT NOT NULL UNIQUE,
    queue_prefix        TEXT NOT NULL REFERENCES task_queues(prefix) ON DELETE RESTRICT,
    parent_id           INTEGER REFERENCES tasks(id) ON DELETE RESTRICT,
    position            INTEGER NOT NULL DEFAULT 0,
    priority            TEXT NOT NULL DEFAULT 'P2'
                        CHECK (priority IN ('P0', 'P1', 'P2', 'P3')),
    title               TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'open'
                        CHECK (status IN ('open', 'in_progress', 'wait_customer', 'done', 'cancelled')),
    pull_request        TEXT NOT NULL DEFAULT '',
    author              TEXT NOT NULL,
    customer            TEXT NOT NULL,
    group_name          TEXT NOT NULL DEFAULT '',
    assignee            TEXT NOT NULL DEFAULT '',
    manual_block_reason TEXT NOT NULL DEFAULT '',
    workflow_version_id INTEGER REFERENCES task_workflow_versions(id) ON DELETE RESTRICT,
    workflow_status     TEXT,
    workflow_revision   INTEGER,
    revision            INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL,
    completed_at        TEXT NOT NULL DEFAULT ''
, started_at TEXT NOT NULL DEFAULT '', workflow_digest TEXT, workflow_paused_reason TEXT NOT NULL DEFAULT '', workflow_owner_kind TEXT NOT NULL DEFAULT '', open_blockers INTEGER NOT NULL DEFAULT 0, budget_usd REAL NOT NULL DEFAULT 0);

CREATE TABLE task_key_aliases (
    old_key    TEXT PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL
);

CREATE TABLE task_relations (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    source_id   INTEGER NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
    target_id   INTEGER NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
    type        TEXT NOT NULL CHECK (type IN ('blocks', 'related')),
    created_by  TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    CHECK (source_id <> target_id),
    UNIQUE (source_id, target_id, type)
);

CREATE TABLE task_comments (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
    author      TEXT NOT NULL,
    body        TEXT NOT NULL,
    revision    INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE task_waiting_for (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id               INTEGER NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
    expected_principal    TEXT NOT NULL,
    requesting_principal  TEXT NOT NULL,
    requesting_comment_id INTEGER NOT NULL REFERENCES task_comments(id) ON DELETE RESTRICT,
    requested_at          TEXT NOT NULL,
    resolving_comment_id  INTEGER REFERENCES task_comments(id) ON DELETE RESTRICT,
    resolved_at           TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_events (
    sequence      INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id      TEXT NOT NULL UNIQUE,
    task_id       INTEGER REFERENCES tasks(id) ON DELETE RESTRICT,
    queue_prefix  TEXT NOT NULL,
    kind          TEXT NOT NULL,
    actor         TEXT NOT NULL,
    task_revision INTEGER NOT NULL DEFAULT 0,
    payload       TEXT NOT NULL DEFAULT '{}',
    created_at    TEXT NOT NULL
);

CREATE TABLE task_notification_outbox (
    notification_id    TEXT PRIMARY KEY,
    event_sequence     INTEGER NOT NULL REFERENCES task_events(sequence) ON DELETE RESTRICT,
    channel            TEXT NOT NULL,
    message_type       TEXT NOT NULL,
    subject            TEXT NOT NULL DEFAULT '{}',
    text               TEXT NOT NULL DEFAULT '',
    data               TEXT NOT NULL DEFAULT '{}',
    attempts           INTEGER NOT NULL DEFAULT 0,
    next_attempt_at    TEXT NOT NULL,
    published_message  TEXT NOT NULL DEFAULT '',
    published_at       TEXT NOT NULL DEFAULT '',
    last_error         TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_workflow_holders (
    task_id       INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    pool          TEXT NOT NULL,
    agent         TEXT NOT NULL,
    dispatched_at TEXT NOT NULL, released INTEGER NOT NULL DEFAULT 0, unavailable_since TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (task_id, pool)
);

CREATE TABLE task_status_visits (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id           INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    sequence          INTEGER NOT NULL,
    status_id         TEXT NOT NULL,
    entered_at        TEXT NOT NULL,
    entered_by        TEXT NOT NULL,
    left_at           TEXT NOT NULL DEFAULT '',
    outcome           TEXT NOT NULL DEFAULT '',
    message           TEXT NOT NULL DEFAULT '',
    idle_iterations   INTEGER NOT NULL DEFAULT 0,
    rejected_requests INTEGER NOT NULL DEFAULT 0,
    script_failures   INTEGER NOT NULL DEFAULT 0, next_watch_at TEXT NOT NULL DEFAULT '', resumed_at TEXT NOT NULL DEFAULT '', workflow_digest TEXT NOT NULL DEFAULT '', owner_pool TEXT NOT NULL DEFAULT '', idle_last_iteration TEXT NOT NULL DEFAULT '',
    UNIQUE (task_id, sequence)
);

CREATE TABLE task_transition_requests (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id        INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    visit_id       INTEGER NOT NULL REFERENCES task_status_visits(id) ON DELETE CASCADE,
    outcome        TEXT NOT NULL,
    message        TEXT NOT NULL DEFAULT '',
    actor          TEXT NOT NULL,
    state          TEXT NOT NULL CHECK(state IN ('pending','applied','rejected','failed','cancelled')),
    result_message TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,
    finished_at    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE task_script_runs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id          INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    visit_id         INTEGER NOT NULL REFERENCES task_status_visits(id) ON DELETE CASCADE,
    request_id       INTEGER REFERENCES task_transition_requests(id) ON DELETE CASCADE,
    kind             TEXT NOT NULL CHECK(kind IN ('check','watch')),
    script           TEXT NOT NULL,
    run_as           TEXT NOT NULL CHECK(run_as IN ('queue','agent')),
    check_index      INTEGER NOT NULL DEFAULT 0,
    state            TEXT NOT NULL CHECK(state IN ('pending','running','finished','interrupted','cancelled')),
    verdict          TEXT NOT NULL DEFAULT '',
    exit_code        INTEGER,
    message          TEXT NOT NULL DEFAULT '',
    cancel_requested INTEGER NOT NULL DEFAULT 0,
    pid              INTEGER,
    created_at       TEXT NOT NULL,
    started_at       TEXT NOT NULL DEFAULT '',
    finished_at      TEXT NOT NULL DEFAULT '',
    log_path         TEXT NOT NULL DEFAULT ''
, holder TEXT NOT NULL DEFAULT '');

CREATE TABLE task_artifacts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    value      TEXT NOT NULL,
    author     TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE UNIQUE INDEX idx_task_workflow_images_name_version ON task_workflow_images(name, version);

CREATE INDEX idx_task_mail_close_outbox_due ON task_mail_close_outbox(next_attempt_at, id);

CREATE INDEX idx_task_queue_owners_agent
    ON task_queue_owners(agent, queue_prefix);

CREATE INDEX idx_task_agent_pool_members_agent
    ON task_agent_pool_members(agent, pool_id);

CREATE INDEX idx_task_queue_workflow_triggers_correlation
    ON task_queue_workflow_triggers(queue_prefix, correlation_key, enabled, id);

CREATE UNIQUE INDEX idx_task_queue_source_runs_one_running
    ON task_queue_source_runs(queue_prefix, source) WHERE state = 'running';

CREATE INDEX idx_task_queue_source_runs_source ON task_queue_source_runs(queue_prefix, source, id);

CREATE INDEX idx_tasks_assignee ON tasks(assignee);

CREATE INDEX idx_tasks_author ON tasks(author);

CREATE INDEX idx_tasks_group ON tasks(group_name);

CREATE INDEX idx_tasks_parent
    ON tasks(parent_id, priority, position, task_key);

CREATE INDEX idx_tasks_queue
    ON tasks(queue_prefix, parent_id, priority, position, task_key);

CREATE INDEX idx_tasks_status ON tasks(status);

CREATE INDEX idx_tasks_workflow_digest ON tasks(workflow_digest, workflow_status);

CREATE INDEX idx_tasks_workflow_version
    ON tasks(workflow_version_id, workflow_status);

CREATE INDEX idx_task_key_aliases_task ON task_key_aliases(task_id);

CREATE INDEX idx_task_relations_target
    ON task_relations(target_id, type, source_id);

CREATE INDEX idx_task_comments_task ON task_comments(task_id, id);

CREATE UNIQUE INDEX idx_task_waiting_open
    ON task_waiting_for(task_id, expected_principal)
    WHERE resolved_at = '';

CREATE INDEX idx_task_waiting_principal
    ON task_waiting_for(expected_principal, resolved_at, task_id);

CREATE INDEX idx_task_events_queue ON task_events(queue_prefix, sequence);

CREATE INDEX idx_task_events_task ON task_events(task_id, sequence);

CREATE INDEX idx_task_outbox_due
    ON task_notification_outbox(published_at, next_attempt_at, event_sequence);

CREATE INDEX idx_task_outbox_question_task
    ON task_notification_outbox(json_extract(data, '$.task_key'))
    WHERE message_type = 'task.question';

CREATE INDEX idx_task_status_visits_next_watch
    ON task_status_visits(next_watch_at) WHERE left_at = '' AND next_watch_at <> '';

CREATE UNIQUE INDEX idx_task_transition_requests_one_pending
    ON task_transition_requests(task_id) WHERE state = 'pending';

CREATE INDEX idx_task_transition_requests_visit ON task_transition_requests(visit_id, created_at);

CREATE INDEX idx_task_script_runs_active
    ON task_script_runs(state) WHERE state IN ('pending', 'running');

CREATE UNIQUE INDEX idx_task_script_runs_one_active
    ON task_script_runs(task_id) WHERE state IN ('pending','running');

CREATE INDEX idx_task_script_runs_request ON task_script_runs(request_id);

CREATE INDEX idx_task_script_runs_task ON task_script_runs(task_id, id);

CREATE INDEX idx_task_script_runs_visit ON task_script_runs(visit_id);

CREATE INDEX idx_task_artifacts_current ON task_artifacts(task_id, name, id DESC);

-- An owner can exist without a selected Goal or even without a pair.
CREATE TABLE goal_owners (
    agent TEXT NOT NULL PRIMARY KEY,
    incarnation TEXT NOT NULL UNIQUE CHECK (
        length(incarnation) = 32 AND length(CAST(incarnation AS BLOB)) = 32
        AND incarnation NOT GLOB '*[^0-9a-f]*'
    ),
    event_after INTEGER NOT NULL CHECK (event_after >= 0),
    applied_revision INTEGER NOT NULL CHECK (applied_revision >= 0),
    completion_seq INTEGER NOT NULL DEFAULT 0 CHECK (completion_seq >= 0),
    completion_id TEXT NOT NULL DEFAULT '',
    CHECK ((completion_seq = 0) = (completion_id = ''))
) STRICT;

CREATE TABLE goal_owner_epoch (
    singleton INTEGER NOT NULL PRIMARY KEY CHECK (singleton = 1),
    generation INTEGER NOT NULL CHECK (generation >= 0)
) STRICT;
INSERT INTO goal_owner_epoch VALUES (1, 0);
