CREATE TABLE site_icons (
    site_id      TEXT PRIMARY KEY NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    base_url     TEXT NOT NULL,
    content_type TEXT NOT NULL,
    image        BLOB,
    refresh_at   INTEGER NOT NULL
);
PRAGMA user_version = 3;
