CREATE TABLE proxy_locations (
    proxy_id     TEXT PRIMARY KEY REFERENCES proxies(id) ON DELETE CASCADE,
    revision     INTEGER NOT NULL,
    probe_id     TEXT NOT NULL,
    exit_ip      TEXT NOT NULL DEFAULT '',
    country_code TEXT NOT NULL DEFAULT '',
    region       TEXT NOT NULL DEFAULT '',
    city         TEXT NOT NULL DEFAULT '',
    source       TEXT NOT NULL DEFAULT '',
    observed_at  INTEGER NOT NULL DEFAULT 0,
    attempted_at INTEGER NOT NULL,
    refresh_at   INTEGER NOT NULL DEFAULT 0,
    error_code   TEXT NOT NULL DEFAULT ''
);
PRAGMA user_version = 12;
