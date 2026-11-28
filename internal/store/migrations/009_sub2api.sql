ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites ADD COLUMN kind TEXT NOT NULL DEFAULT 'new-api' CHECK(kind IN ('new-api','sub2api'));

CREATE TABLE sub2api_checkin_configs (
    site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    config TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    refresh_not_before_ms INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE sub2api_sessions (
    account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    refresh_box BLOB,
    refresh_fingerprint BLOB UNIQUE,
    expires_at_ms INTEGER,
    refresh_due_ms INTEGER,
    revision INTEGER NOT NULL DEFAULT 1,
    refresh_owner TEXT,
    lease_until_ms INTEGER,
    last_refresh_ms INTEGER,
    refresh_result TEXT NOT NULL DEFAULT '',
    failures INTEGER NOT NULL DEFAULT 0,
    needs_credentials INTEGER NOT NULL DEFAULT 0,
    user_id INTEGER,
    check_identity INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX sub2api_refresh_due ON sub2api_sessions(refresh_due_ms) WHERE refresh_box IS NOT NULL AND needs_credentials=0;

ALTER TABLE runs ADD COLUMN verify_config TEXT;
ALTER TABLE runs ADD COLUMN submit_ack INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN reward_value TEXT;
PRAGMA user_version=9;
