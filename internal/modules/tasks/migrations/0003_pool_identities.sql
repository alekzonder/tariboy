-- One local identity per agent, shared across every pool and queue.
CREATE TABLE pool_member_identities (
    agent TEXT NOT NULL PRIMARY KEY,
    incarnation TEXT NOT NULL CHECK (
        typeof(incarnation) = 'text' AND length(incarnation) = 32
        AND length(CAST(incarnation AS BLOB)) = 32
        AND incarnation NOT GLOB '*[^0-9a-f]*'
    )
);
