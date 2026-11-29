-- Balances and login sessions retain attempt IDs after their history is removed.
-- Keep those IDs increasing, including when every attempt has been deleted.
DROP TRIGGER account_attempt_started;
CREATE TABLE attempts_v22 (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
 step TEXT NOT NULL CHECK(step IN ('status','submit','verify')),
 credential_version INTEGER NOT NULL,
 started_at INTEGER NOT NULL,
 finished_at INTEGER,
 http_status INTEGER,
 result_code TEXT,
 endpoint TEXT,
 challenge TEXT,
 response_detail TEXT,
 method TEXT CHECK(method IN ('GET','POST'))
);
INSERT INTO attempts_v22 SELECT id,run_id,step,credential_version,started_at,finished_at,http_status,result_code,endpoint,challenge,response_detail,method FROM attempts;
DROP TABLE attempts;
ALTER TABLE attempts_v22 RENAME TO attempts;
CREATE INDEX attempts_by_run ON attempts(run_id,id);
INSERT INTO sqlite_sequence(name,seq)
 SELECT 'attempts',0 WHERE NOT EXISTS(SELECT 1 FROM sqlite_sequence WHERE name='attempts');
UPDATE sqlite_sequence SET seq=MAX(seq,COALESCE((SELECT MAX(attempt_id) FROM account_balances),0)) WHERE name='attempts';
CREATE TRIGGER account_attempt_started AFTER INSERT ON attempts
BEGIN
 UPDATE accounts SET last_run_at=NEW.started_at
 WHERE id=(SELECT account_id FROM runs WHERE id=NEW.run_id)
 AND (last_run_at IS NULL OR last_run_at<NEW.started_at);
END;

CREATE TABLE history_cleanup_settings (
 id INTEGER PRIMARY KEY CHECK(id=1),
 enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
 retention_days INTEGER NOT NULL DEFAULT 30 CHECK(retention_days BETWEEN 1 AND 36500),
 revision INTEGER NOT NULL DEFAULT 1,
 next_run_at INTEGER
);
INSERT INTO history_cleanup_settings(id) VALUES(1);
CREATE TABLE history_cleanup_jobs (
 id TEXT PRIMARY KEY NOT NULL,
 trigger TEXT NOT NULL CHECK(trigger IN ('manual','automatic')),
 state TEXT NOT NULL CHECK(state IN ('preview','queued','running','succeeded','failed','canceled')),
 scope_json TEXT NOT NULL,
 cutoffs_json TEXT NOT NULL,
 as_of INTEGER NOT NULL,
 max_run_id INTEGER NOT NULL,
 matched INTEGER NOT NULL,
 eligible INTEGER NOT NULL,
 deleted INTEGER NOT NULL DEFAULT 0,
 skipped INTEGER NOT NULL DEFAULT 0,
 skip_reasons_json TEXT NOT NULL DEFAULT '{}',
 cursor INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL,
 started_at INTEGER,
 finished_at INTEGER,
 error_code TEXT NOT NULL DEFAULT '',
 lease_owner TEXT,
 lease_until INTEGER,
 CHECK((lease_owner IS NULL)=(lease_until IS NULL))
);
CREATE UNIQUE INDEX history_cleanup_active ON history_cleanup_jobs((1)) WHERE state IN ('queued','running');
CREATE TABLE history_cleanup_items (
 job_id TEXT NOT NULL REFERENCES history_cleanup_jobs(id) ON DELETE CASCADE,
 run_id INTEGER NOT NULL,
 PRIMARY KEY(job_id,run_id)
);
CREATE INDEX runs_cleanup_date ON runs(target_day,id);
CREATE INDEX notification_changes_run ON notification_run_changes(run_id,processed_at);
CREATE INDEX notification_deliveries_run ON notification_deliveries(run_id,state);
CREATE INDEX notification_deliveries_batch ON notification_deliveries(batch_id,state);
PRAGMA user_version=22;
