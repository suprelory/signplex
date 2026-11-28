ALTER TABLE sites ADD COLUMN kind_v10 TEXT NOT NULL DEFAULT 'new-api'
    CHECK (kind_v10 IN ('new-api','sub2api','anyrouter'));
UPDATE sites SET kind_v10=kind;
ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites RENAME COLUMN kind_v10 TO kind;

CREATE TABLE anyrouter_checkin_configs (
    site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    config TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE anyrouter_sessions (
    account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    verified_user_id INTEGER,
    revision INTEGER NOT NULL DEFAULT 1,
    owner TEXT,
    lease_until INTEGER,
    needs_credentials INTEGER NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    CHECK ((owner IS NULL) = (lease_until IS NULL))
);
ALTER TABLE runs ADD COLUMN reward_source TEXT;
ALTER TABLE attempts ADD COLUMN endpoint TEXT;
PRAGMA user_version=10;
