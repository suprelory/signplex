CREATE TABLE proxy_pools (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL UNIQUE,
    revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE proxy_nodes (
    id TEXT PRIMARY KEY NOT NULL,
    pool_id TEXT NOT NULL REFERENCES proxy_pools(id) ON DELETE CASCADE,
    address TEXT NOT NULL,
    authenticated INTEGER NOT NULL,
    endpoint_box BLOB NOT NULL
);
CREATE INDEX proxy_nodes_by_pool ON proxy_nodes(pool_id);
ALTER TABLE sites ADD COLUMN proxy_pool_id TEXT REFERENCES proxy_pools(id) ON DELETE RESTRICT;
ALTER TABLE accounts ADD COLUMN proxy_pool_id TEXT REFERENCES proxy_pools(id) ON DELETE RESTRICT;
PRAGMA user_version = 7;
