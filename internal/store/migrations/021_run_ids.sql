-- Deleted history must not let a stale run URL point at a different account.
ALTER TABLE settings ADD COLUMN last_run_id INTEGER NOT NULL DEFAULT 0;
UPDATE settings SET last_run_id=(SELECT COALESCE(MAX(id),0) FROM runs) WHERE id=1;
CREATE TRIGGER remember_run_id AFTER INSERT ON runs
BEGIN
 UPDATE settings SET last_run_id=MAX(last_run_id,NEW.id) WHERE id=1;
END;
PRAGMA user_version=21;
