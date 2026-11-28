DROP TRIGGER balance_run_finished;

-- v14 only knew the credentials of snapshots that still matched the account revision.
DELETE FROM account_balances AS b WHERE NOT EXISTS (
    SELECT 1 FROM accounts a WHERE a.id = b.account_id AND a.balance_revision = b.revision
);
UPDATE account_balances SET revision = (SELECT credential_version FROM accounts WHERE id = account_id);
ALTER TABLE account_balances RENAME COLUMN revision TO credential_version;
ALTER TABLE account_balances DROP COLUMN checked_at;
ALTER TABLE account_balances ADD COLUMN attempt_id INTEGER NOT NULL DEFAULT 0;

-- Older AgentRouter versions kept the last trusted reading with the account session.
INSERT INTO account_balances(account_id, credential_version, quota, usd, rate_source, balance_at, reason)
SELECT s.account_id, a.credential_version, s.balance_quota, s.balance_usd, COALESCE(s.balance_rate_source, ''),
       s.balance_at, ''
FROM agentrouter_sessions s JOIN accounts a ON a.id = s.account_id
WHERE s.balance_usd IS NOT NULL AND s.balance_at IS NOT NULL
ON CONFLICT(account_id) DO UPDATE SET quota = excluded.quota, usd = excluded.usd, rate_source = excluded.rate_source,
    balance_at = excluded.balance_at, reason = ''
WHERE excluded.balance_at > COALESCE(account_balances.balance_at, 0);

PRAGMA user_version = 15;
