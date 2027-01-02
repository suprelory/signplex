ALTER TABLE history_cleanup_jobs ADD COLUMN deliveries_deleted INTEGER NOT NULL DEFAULT 0;

CREATE INDEX deliveries_cleanup_time
 ON notification_deliveries(state,COALESCE(finished_at,sent_at,created_at))
 WHERE history_deleted_at IS NULL AND state IN ('sent','failed','canceled');

PRAGMA user_version=29;
