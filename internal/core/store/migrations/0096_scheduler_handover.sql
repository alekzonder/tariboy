-- Freeze only calendar data. Never follow a recycled name to a new owner.
CREATE TABLE scheduler_handover (
    agent TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    spec TEXT NOT NULL,
    recipient TEXT NOT NULL,
    message_template TEXT NOT NULL,
    next_fire_at TEXT NOT NULL,
    enabled INTEGER NOT NULL,
    created_at TEXT NOT NULL
);

-- A schedule with no remaining owner stays in the source for recovery.
INSERT INTO scheduler_handover
SELECT s.agent, i.incarnation, s.id, s.kind, s.spec, s.recipient,
       s.message_template, s.next_fire_at, s.enabled, s.created_at
FROM schedules s JOIN agent_identities i ON i.name = s.agent
WHERE coalesce(s.correlation_id, '') = '';

INSERT INTO scheduler_handover
SELECT a.name, i.incarnation, '', 'rrule', a.schedule_rrule, '', '', '', 1, ''
FROM agents a JOIN agent_identities i ON i.name = a.name
WHERE a.schedule_rrule <> '';
