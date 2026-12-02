ALTER TABLE runs ADD COLUMN execution_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN retry_not_before INTEGER;
ALTER TABLE attempts ADD COLUMN execution_no INTEGER NOT NULL DEFAULT 0;
ALTER TABLE attempts ADD COLUMN trigger_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE attempts ADD COLUMN config_revision INTEGER;
ALTER TABLE attempts ADD COLUMN request_config TEXT;
ALTER TABLE attempts ADD COLUMN network_cause TEXT;

-- Retain the last legacy submission's rules as history before new executions
-- start using the current configuration. Credentials are never copied here.
UPDATE attempts SET request_config=(SELECT verify_config FROM runs WHERE runs.id=attempts.run_id)
WHERE step='submit' AND id=(SELECT MAX(a.id) FROM attempts a WHERE a.run_id=attempts.run_id AND a.step='submit')
AND run_id IN (SELECT r.id FROM runs r JOIN accounts a ON a.id=r.account_id JOIN sites s ON s.id=a.site_id WHERE s.kind='custom-http');
UPDATE runs SET execution_count=(SELECT COUNT(*) FROM attempts WHERE run_id=runs.id AND step='submit')
WHERE account_id IN (SELECT a.id FROM accounts a JOIN sites s ON s.id=a.site_id WHERE s.kind='custom-http');

-- Recovery checks the run's timezone before any network request. Past-day
-- entries expire there; eligible current-day entries restart the full flow.
UPDATE runs SET state='signed',reason=NULL,remote_day=target_day,next_try_at=NULL,retry_count=0
WHERE state IN ('submitting','verifying','unknown') AND submit_ack=1
AND account_id IN (SELECT a.id FROM accounts a JOIN sites s ON s.id=a.site_id WHERE s.kind='custom-http' AND a.credential_version=runs.submit_version);
UPDATE runs SET state='failed',reason=COALESCE(NULLIF(reason,''),'interrupted'),retry_count=0,
 next_try_at=CASE WHEN COALESCE(reason,'') IN ('','network','proxy_unavailable','remote_unavailable','rate_limit','settings_unavailable','no_record','submit_unconfirmed','invalid_response','interrupted','receipt_only','config_changed','credential_changed') THEN COALESCE(next_try_at,0) END
WHERE state IN ('submitting','verifying','unknown')
AND account_id IN (SELECT a.id FROM accounts a JOIN sites s ON s.id=a.site_id WHERE s.kind='custom-http');

ALTER TABLE notification_run_changes ADD COLUMN next_try_at INTEGER;
UPDATE notification_run_changes SET next_try_at=(SELECT next_try_at FROM runs WHERE runs.id=run_id)
WHERE processed_at IS NULL;
DROP TRIGGER notification_run_result;
CREATE TRIGGER notification_run_result AFTER UPDATE OF state,reason,remote_day,lease_id,next_try_at ON runs
WHEN NEW.lease_id IS NULL
 AND EXISTS(SELECT 1 FROM notification_batch_members WHERE run_id=NEW.id)
 AND (NEW.state IN ('signed','confirmed','already_signed','needs_action','unknown','failed','expired')
      OR (NEW.remote_day IS NOT NULL AND NEW.remote_day<>NEW.target_day))
 AND (OLD.state IS NOT NEW.state OR OLD.reason IS NOT NEW.reason
      OR OLD.remote_day IS NOT NEW.remote_day OR OLD.lease_id IS NOT NULL OR OLD.next_try_at IS NOT NEW.next_try_at)
BEGIN
 INSERT INTO notification_run_changes(run_id,state,reason,remote_day,occurred_at,next_try_at)
 VALUES(NEW.id,NEW.state,COALESCE(NEW.reason,''),COALESCE(NEW.remote_day,''),NEW.updated_at,NEW.next_try_at);
END;
PRAGMA user_version=24;
