CREATE TABLE sites (
    id            TEXT PRIMARY KEY NOT NULL,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'new-api' CHECK (kind = 'new-api'),
    base_url      TEXT NOT NULL UNIQUE,
    timezone      TEXT NOT NULL,
    default_cron  TEXT NOT NULL,
    enabled       INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1))
);

CREATE TABLE accounts (
    id                 TEXT PRIMARY KEY NOT NULL,
    site_id            TEXT NOT NULL REFERENCES sites(id) ON DELETE RESTRICT,
    name               TEXT NOT NULL,
    token_box          BLOB NOT NULL,
    token_fingerprint  BLOB NOT NULL,
    credential_version INTEGER NOT NULL DEFAULT 1,
    cron_override      TEXT,
    enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_due_at        INTEGER,
    UNIQUE (site_id, name),
    UNIQUE (site_id, token_fingerprint)
);

CREATE TABLE runs (
    id             INTEGER PRIMARY KEY,
    account_id     TEXT NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    target_day     TEXT NOT NULL,
    timezone       TEXT NOT NULL,
    retry_count    INTEGER NOT NULL DEFAULT 0,
    submit_version INTEGER,
    duplicate_reply INTEGER NOT NULL DEFAULT 0,
    first_trigger  TEXT NOT NULL CHECK (first_trigger IN ('scheduled', 'manual')),
    state          TEXT NOT NULL CHECK (state IN (
        'pending', 'checking', 'submitting', 'verifying', 'signed',
        'already_signed', 'confirmed', 'needs_action', 'failed', 'unknown', 'expired'
    )),
    reason         TEXT,
    remote_day     TEXT,
    reward_quota   INTEGER,
    next_try_at    INTEGER,
    lease_id       TEXT,
    lease_until    INTEGER,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    UNIQUE (account_id, target_day)
);

CREATE TABLE attempts (
    id                 INTEGER PRIMARY KEY,
    run_id             INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
    step               TEXT NOT NULL CHECK (step IN ('status', 'submit', 'verify')),
    credential_version INTEGER NOT NULL,
    started_at         INTEGER NOT NULL,
    finished_at        INTEGER,
    http_status        INTEGER,
    result_code        TEXT
);

CREATE INDEX accounts_due ON accounts(next_due_at) WHERE enabled = 1;
CREATE INDEX runs_due ON runs(state, next_try_at);
CREATE INDEX attempts_by_run ON attempts(run_id, id);


CREATE TABLE key_check (value BLOB NOT NULL);
PRAGMA user_version=1;
