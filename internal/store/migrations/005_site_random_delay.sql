ALTER TABLE sites ADD COLUMN random_delay_minutes INTEGER NOT NULL DEFAULT 0 CHECK (random_delay_minutes >= 0);
ALTER TABLE accounts ADD COLUMN next_scheduled_at INTEGER;
UPDATE accounts SET next_scheduled_at = next_due_at WHERE next_due_at IS NOT NULL;

PRAGMA user_version = 5;
