ALTER TABLE sites ADD COLUMN kind_v19 TEXT NOT NULL DEFAULT 'new-api'
  CHECK (kind_v19 IN ('new-api','sub2api','anyrouter','agentrouter','custom-http'));
UPDATE sites SET kind_v19=kind;
ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites RENAME COLUMN kind_v19 TO kind;

CREATE TABLE custom_http_checkin_configs (
  site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
  config TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1
);
ALTER TABLE accounts ADD COLUMN custom_credential_fields TEXT;
ALTER TABLE attempts ADD COLUMN method TEXT CHECK(method IN ('GET','POST'));
UPDATE attempts SET method=CASE WHEN step='submit' THEN 'POST' ELSE 'GET' END;

CREATE TRIGGER custom_http_balance_changed AFTER UPDATE OF config ON custom_http_checkin_configs
WHEN NEW.config<>OLD.config
BEGIN
  UPDATE accounts SET balance_revision=balance_revision+1 WHERE site_id=NEW.site_id;
END;
PRAGMA user_version=19;
