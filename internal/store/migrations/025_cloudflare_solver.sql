-- Cloudflare Solver is self-hosted. Its address is non-secret configuration,
-- and only that provider may have one. The new platform starts disabled.
CREATE TABLE verification_platforms_v25 (
    provider     TEXT PRIMARY KEY NOT NULL CHECK (provider IN ('pigeonw', 'solverq', 'cloudflare-solver')),
    enabled      INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    api_key_box  BLOB,
    revision     INTEGER NOT NULL DEFAULT 1,
    probe_seq    INTEGER NOT NULL DEFAULT 0,
    snapshot     TEXT,
    observed_at  INTEGER,
    tested_at    INTEGER,
    last_result  TEXT NOT NULL DEFAULT '',
    last_http    INTEGER NOT NULL DEFAULT 0,
    base_url     TEXT NOT NULL DEFAULT '',
    CHECK (enabled = 0 OR api_key_box IS NOT NULL),
    CHECK ((snapshot IS NULL) = (observed_at IS NULL)),
    CHECK (provider = 'cloudflare-solver' OR base_url = ''),
    CHECK (enabled = 0 OR provider <> 'cloudflare-solver' OR base_url <> '')
);
INSERT INTO verification_platforms_v25(provider,enabled,api_key_box,revision,probe_seq,snapshot,observed_at,tested_at,last_result,last_http)
 SELECT provider,enabled,api_key_box,revision,probe_seq,snapshot,observed_at,tested_at,last_result,last_http FROM verification_platforms;
DROP TABLE verification_platforms;
ALTER TABLE verification_platforms_v25 RENAME TO verification_platforms;
INSERT INTO verification_platforms(provider) VALUES ('cloudflare-solver');

CREATE TABLE verification_tasks_v25 (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL CHECK (provider IN ('pigeonw','solverq','cloudflare-solver')),
    started_at INTEGER NOT NULL,
    finished_at INTEGER,
    result_code TEXT NOT NULL DEFAULT 'processing',
    http_status INTEGER NOT NULL DEFAULT 0
);
INSERT INTO verification_tasks_v25 SELECT id,run_id,provider,started_at,finished_at,result_code,http_status FROM verification_tasks;
DROP TABLE verification_tasks;
ALTER TABLE verification_tasks_v25 RENAME TO verification_tasks;
CREATE INDEX verification_tasks_by_run ON verification_tasks(run_id,id);
PRAGMA user_version=25;
