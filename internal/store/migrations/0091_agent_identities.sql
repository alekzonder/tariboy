-- Local metadata stays outside the portable agent rows. A forced restore
-- deletes and reinserts the agent, so it gets a fresh identity too.
CREATE TABLE agent_identities (
    name TEXT NOT NULL PRIMARY KEY REFERENCES agents(name) ON DELETE CASCADE,
    incarnation TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16)))),
    event_after INTEGER NOT NULL CHECK (typeof(event_after) = 'integer' AND event_after >= 0)
);

-- Earlier restores need not have left an event. Preserve all pending work
-- from each follower's saved cursor instead of guessing a cutoff.
INSERT INTO agent_identities(name, event_after)
SELECT name, 0 FROM agents;

-- Retention can empty the log. Its last allocated sequence survives and
-- precedes the agent.created event that Store.Create appends next.
CREATE TRIGGER agents_insert_identity AFTER INSERT ON agents
BEGIN
    INSERT INTO agent_identities(name, event_after)
    VALUES (NEW.name, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'module_events'), 0));
END;
