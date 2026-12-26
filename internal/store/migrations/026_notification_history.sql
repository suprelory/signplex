ALTER TABLE notification_deliveries ADD COLUMN history_deleted_at INTEGER;
PRAGMA user_version=26;
