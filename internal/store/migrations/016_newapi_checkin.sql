ALTER TABLE runs ADD COLUMN receipt_quota INTEGER;
ALTER TABLE attempts ADD COLUMN response_detail TEXT;
PRAGMA user_version = 16;
