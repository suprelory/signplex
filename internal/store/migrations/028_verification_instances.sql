-- Custom platforms start empty. Discard fixed slots, never copy their keys.
DROP TABLE verification_platforms;
CREATE TABLE verification_platforms (
    provider TEXT PRIMARY KEY NOT NULL CHECK (length(provider)>0),
    name TEXT NOT NULL CHECK (length(name)>0),
    sort_order INTEGER NOT NULL,
    base_url TEXT NOT NULL DEFAULT '',
    config TEXT NOT NULL CHECK(json_valid(config)),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0,1)),
    api_key_box BLOB,
    revision INTEGER NOT NULL DEFAULT 1,
    probe_seq INTEGER NOT NULL DEFAULT 0,
    tested_at INTEGER,
    last_result TEXT NOT NULL DEFAULT '',
    last_http INTEGER NOT NULL DEFAULT 0,
    balance_seq INTEGER NOT NULL DEFAULT 0,
    balance_result TEXT NOT NULL DEFAULT '',
    balance TEXT,
    observed_at INTEGER,
    CHECK (enabled=0 OR base_url<>''),
    CHECK ((balance IS NULL) = (observed_at IS NULL))
);
CREATE INDEX verification_platforms_order ON verification_platforms(sort_order,provider);

-- A task retains its original display name even after a rename or deletion.
CREATE TABLE verification_history (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL CHECK (length(provider)>0),
    started_at INTEGER NOT NULL,
    finished_at INTEGER,
    result_code TEXT NOT NULL DEFAULT 'processing',
    http_status INTEGER NOT NULL DEFAULT 0,
    platform_name TEXT NOT NULL CHECK (length(platform_name)>0)
);
INSERT INTO verification_history
SELECT t.*,t.provider FROM verification_tasks t;
DROP TABLE verification_tasks;
ALTER TABLE verification_history RENAME TO verification_tasks;
CREATE INDEX verification_tasks_by_run ON verification_tasks(run_id,id);
PRAGMA user_version=28;
