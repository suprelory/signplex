ALTER TABLE sites ADD COLUMN kind_v11 TEXT NOT NULL DEFAULT 'new-api'
  CHECK (kind_v11 IN ('new-api','sub2api','anyrouter','agentrouter'));
UPDATE sites SET kind_v11 = kind;
ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites RENAME COLUMN kind_v11 TO kind;

CREATE TABLE agentrouter_sessions (
  account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  verified_user_id INTEGER CHECK (verified_user_id > 0),
  bound_login_fingerprint BLOB,
  session_box BLOB,
  revision INTEGER NOT NULL DEFAULT 1,
  owner TEXT,
  lease_until INTEGER,
  needs_credentials INTEGER NOT NULL DEFAULT 0 CHECK (needs_credentials IN (0,1)),
  reason TEXT NOT NULL DEFAULT '',
  last_login_at INTEGER,
  last_login_result TEXT NOT NULL DEFAULT '',
  session_updated_at INTEGER,
  balance_quota INTEGER,
  balance_usd TEXT,
  balance_rate_source TEXT,
  balance_at INTEGER,
  CHECK ((owner IS NULL) = (lease_until IS NULL))
);
PRAGMA user_version = 11;
