CREATE TABLE proxies (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL UNIQUE,
    revision INTEGER NOT NULL DEFAULT 1,
    address TEXT NOT NULL,
    authenticated INTEGER NOT NULL CHECK (authenticated IN (0, 1)),
    endpoint_box BLOB NOT NULL
);
ALTER TABLE sites ADD COLUMN proxy_id TEXT REFERENCES proxies(id) ON DELETE RESTRICT;
ALTER TABLE accounts ADD COLUMN proxy_id TEXT REFERENCES proxies(id) ON DELETE RESTRICT;
PRAGMA user_version = 8;
