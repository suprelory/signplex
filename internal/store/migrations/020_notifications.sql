CREATE TABLE notification_channels (
 id TEXT PRIMARY KEY NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1,
 routing_epoch INTEGER NOT NULL DEFAULT 1, proxy_id TEXT REFERENCES proxies(id) ON DELETE RESTRICT,
 filters_json TEXT NOT NULL, config_box BLOB, rate_key TEXT NOT NULL,
 created_at INTEGER NOT NULL, deleted_at INTEGER
);
CREATE TABLE notification_batches (
 id TEXT PRIMARY KEY NOT NULL, trigger TEXT NOT NULL, created_at INTEGER NOT NULL,
 first_pass_at INTEGER, deadline_at INTEGER NOT NULL, closed_at INTEGER
);
CREATE TABLE notification_batch_members (
 run_id INTEGER PRIMARY KEY REFERENCES runs(id) ON DELETE RESTRICT,
 batch_id TEXT NOT NULL REFERENCES notification_batches(id), site_id TEXT NOT NULL,
 display_snapshot TEXT NOT NULL, last_change_id INTEGER NOT NULL DEFAULT 0,
 alert_episode INTEGER NOT NULL DEFAULT 0, alert_open INTEGER NOT NULL DEFAULT 0,
 signed_in_batch INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX notification_members_batch ON notification_batch_members(batch_id,run_id);
CREATE TABLE notification_batch_targets (
 batch_id TEXT NOT NULL REFERENCES notification_batches(id),
 channel_id TEXT NOT NULL REFERENCES notification_channels(id),
 routing_epoch INTEGER NOT NULL, filters_json TEXT NOT NULL,
 PRIMARY KEY(batch_id,channel_id)
);
CREATE TABLE notification_run_changes (
 id INTEGER PRIMARY KEY AUTOINCREMENT, run_id INTEGER NOT NULL REFERENCES runs(id),
 state TEXT NOT NULL, reason TEXT NOT NULL, remote_day TEXT NOT NULL,
 occurred_at INTEGER NOT NULL, processed_at INTEGER
);
CREATE INDEX notification_changes_pending ON notification_run_changes(id) WHERE processed_at IS NULL;
CREATE INDEX notification_batches_open ON notification_batches(deadline_at) WHERE closed_at IS NULL;
CREATE TABLE notification_deliveries (
 id TEXT PRIMARY KEY NOT NULL, channel_id TEXT NOT NULL REFERENCES notification_channels(id),
 routing_epoch INTEGER NOT NULL, revision INTEGER, event_key TEXT NOT NULL, kind TEXT NOT NULL,
 batch_id TEXT REFERENCES notification_batches(id), run_id INTEGER REFERENCES runs(id),
 depends_on TEXT REFERENCES notification_deliveries(id), payload BLOB,
 state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','sending','sent','retry_wait','failed','canceled')),
 attempts INTEGER NOT NULL DEFAULT 0, cycle_attempts INTEGER NOT NULL DEFAULT 0,
 next_attempt_at INTEGER NOT NULL, lease_owner TEXT, lease_until INTEGER,
 last_http INTEGER, last_error_code TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, finished_at INTEGER, sent_at INTEGER,
 UNIQUE(channel_id,event_key)
);
CREATE INDEX notification_deliveries_due ON notification_deliveries(state,next_attempt_at);
CREATE INDEX notification_deliveries_history ON notification_deliveries(channel_id,created_at DESC);
CREATE UNIQUE INDEX notification_channel_sending ON notification_deliveries(channel_id) WHERE state='sending';
CREATE TABLE notification_delivery_attempts (
 delivery_id TEXT NOT NULL REFERENCES notification_deliveries(id), attempt_no INTEGER NOT NULL,
 started_at INTEGER NOT NULL, finished_at INTEGER, http_status INTEGER,
 error_code TEXT NOT NULL DEFAULT '', provider_message_id TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(delivery_id,attempt_no)
);
CREATE TABLE notification_rate_limits (
 rate_key TEXT PRIMARY KEY NOT NULL, next_at INTEGER NOT NULL DEFAULT 0,
 cooldown_until INTEGER NOT NULL DEFAULT 0
);

CREATE TRIGGER notification_run_result AFTER UPDATE OF state,reason,remote_day,lease_id ON runs
WHEN NEW.lease_id IS NULL
 AND EXISTS(SELECT 1 FROM notification_batch_members WHERE run_id=NEW.id)
 AND (NEW.state IN ('signed','confirmed','already_signed','needs_action','unknown','failed','expired')
      OR (NEW.remote_day IS NOT NULL AND NEW.remote_day<>NEW.target_day))
 AND (OLD.state IS NOT NEW.state OR OLD.reason IS NOT NEW.reason
      OR OLD.remote_day IS NOT NEW.remote_day OR OLD.lease_id IS NOT NULL)
BEGIN
 INSERT INTO notification_run_changes(run_id,state,reason,remote_day,occurred_at)
 VALUES(NEW.id,NEW.state,COALESCE(NEW.reason,''),COALESCE(NEW.remote_day,''),NEW.updated_at);
END;
PRAGMA user_version=20;
