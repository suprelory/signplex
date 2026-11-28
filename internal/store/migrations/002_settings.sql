CREATE TABLE settings (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    user_agent TEXT
);
INSERT INTO settings (id) VALUES (1);
PRAGMA user_version = 2;
