CREATE TABLE verification_platforms (
    provider     TEXT PRIMARY KEY NOT NULL CHECK (provider IN ('pigeonw', 'solverq')),
    enabled      INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    api_key_box  BLOB,
    revision     INTEGER NOT NULL DEFAULT 1,
    probe_seq    INTEGER NOT NULL DEFAULT 0,
    snapshot     TEXT,
    observed_at  INTEGER,
    tested_at    INTEGER,
    last_result  TEXT NOT NULL DEFAULT '',
    last_http    INTEGER NOT NULL DEFAULT 0,
    CHECK (enabled = 0 OR api_key_box IS NOT NULL),
    CHECK ((snapshot IS NULL) = (observed_at IS NULL))
);
INSERT INTO verification_platforms(provider) VALUES ('pigeonw'), ('solverq');
PRAGMA user_version = 17;
