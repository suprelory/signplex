CREATE INDEX runs_by_state_day ON runs(state, target_day DESC, id DESC);

CREATE INDEX deliveries_visible_time
 ON notification_deliveries(created_at DESC, id DESC)
 WHERE history_deleted_at IS NULL;

CREATE INDEX deliveries_visible_channel_sent
 ON notification_deliveries(channel_id, sent_at DESC)
 WHERE history_deleted_at IS NULL;

PRAGMA user_version=27;
