CREATE TABLE verification_tasks (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL CHECK (provider IN ('pigeonw','solverq')),
    started_at INTEGER NOT NULL,
    finished_at INTEGER,
    result_code TEXT NOT NULL DEFAULT 'processing',
    http_status INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX verification_tasks_by_run ON verification_tasks(run_id,id);
PRAGMA user_version=18;
