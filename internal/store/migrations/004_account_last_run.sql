ALTER TABLE accounts ADD COLUMN last_run_at INTEGER;

UPDATE accounts
SET last_run_at = (
    SELECT MAX(t.started_at)
    FROM runs r JOIN attempts t ON t.run_id = r.id
    WHERE r.account_id = accounts.id
);

CREATE TRIGGER account_attempt_started AFTER INSERT ON attempts
BEGIN
    UPDATE accounts SET last_run_at = NEW.started_at
    WHERE id = (SELECT account_id FROM runs WHERE id = NEW.run_id)
      AND (last_run_at IS NULL OR last_run_at < NEW.started_at);
END;

PRAGMA user_version = 4;
