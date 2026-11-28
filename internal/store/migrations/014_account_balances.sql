ALTER TABLE accounts ADD COLUMN balance_revision INTEGER NOT NULL DEFAULT 0;

CREATE TABLE account_balances (
    account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    quota INTEGER,
    usd TEXT,
    rate_source TEXT NOT NULL,
    balance_at INTEGER,
    reason TEXT NOT NULL,
    checked_at INTEGER NOT NULL
);

CREATE TRIGGER balance_account_changed AFTER UPDATE OF credential_version, proxy_id ON accounts
WHEN NEW.credential_version <> OLD.credential_version OR NEW.proxy_id IS NOT OLD.proxy_id
BEGIN
    UPDATE accounts SET balance_revision = balance_revision + 1 WHERE id = NEW.id;
END;

CREATE TRIGGER balance_site_proxy_changed AFTER UPDATE OF proxy_id ON sites
WHEN NEW.proxy_id IS NOT OLD.proxy_id
BEGIN
    UPDATE accounts SET balance_revision = balance_revision + 1 WHERE site_id = NEW.id AND proxy_id IS NULL;
END;

CREATE TRIGGER balance_proxy_changed AFTER UPDATE OF endpoint_box ON proxies
WHEN NEW.endpoint_box IS NOT OLD.endpoint_box
BEGIN
    UPDATE accounts SET balance_revision = balance_revision + 1
    WHERE proxy_id = NEW.id OR (proxy_id IS NULL AND site_id IN (SELECT id FROM sites WHERE proxy_id = NEW.id));
END;

CREATE TRIGGER balance_run_finished AFTER UPDATE OF state ON runs
WHEN NEW.state <> OLD.state AND NEW.state IN ('signed','already_signed','confirmed','unknown','needs_action','failed','expired')
BEGIN
    -- A completed run can change the amount, but the last reading still belongs to this account.
    UPDATE account_balances SET revision = revision + 1, checked_at = 0
    WHERE account_id = NEW.account_id AND usd IS NOT NULL
      AND revision = (SELECT balance_revision FROM accounts WHERE id = NEW.account_id);
    UPDATE accounts SET balance_revision = balance_revision + 1 WHERE id = NEW.account_id;
END;

PRAGMA user_version = 14;
