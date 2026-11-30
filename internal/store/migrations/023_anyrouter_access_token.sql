DROP TABLE anyrouter_checkin_configs;
ALTER TABLE anyrouter_sessions DROP COLUMN auth_mode;
PRAGMA user_version = 23;
