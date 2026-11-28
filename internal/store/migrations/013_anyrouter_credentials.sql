ALTER TABLE anyrouter_sessions ADD COLUMN auth_mode TEXT NOT NULL DEFAULT 'cookie'
    CHECK (auth_mode IN ('cookie', 'bearer'));
ALTER TABLE attempts ADD COLUMN challenge TEXT;
PRAGMA user_version = 13;
