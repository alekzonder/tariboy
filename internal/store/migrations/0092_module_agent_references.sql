-- Module-owned holds survive disablement and a missing plugin record.
-- Embedded Tasks keeps its own foreign key and seeds neither table.
CREATE TABLE module_agent_references (
    module TEXT NOT NULL,
    agent TEXT NOT NULL REFERENCES agents(name) ON DELETE RESTRICT,
    PRIMARY KEY (module, agent)
);
CREATE INDEX idx_module_agent_references_agent ON module_agent_references(agent, module);

-- Keep a version even when the owner releases its last reference.
CREATE TABLE module_agent_reference_versions (
    module TEXT NOT NULL PRIMARY KEY,
    version TEXT NOT NULL
);
