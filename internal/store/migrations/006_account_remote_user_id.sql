ALTER TABLE accounts ADD COLUMN remote_user_id INTEGER CHECK (remote_user_id > 0);

PRAGMA user_version = 6;
