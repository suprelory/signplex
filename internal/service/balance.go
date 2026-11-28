package service

import (
	"context"
	"database/sql"
	"errors"

	"signplex/internal/store"
)

type AccountBalance struct {
	Quota      *int64  `json:"quota,string"`
	USD        *string `json:"balance_usd"`
	RateSource string  `json:"rate_source,omitempty"`
	At         *int64  `json:"balance_at,omitempty"`
	Stale      bool    `json:"stale,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Version    int     `json:"credential_version"`
}

const balanceSelect = `SELECT b.account_id,b.credential_version,b.quota,b.usd,b.rate_source,b.balance_at,b.reason
 FROM account_balances b JOIN accounts a ON a.id=b.account_id AND a.credential_version=b.credential_version`

func scanBalance(row scanner) (string, AccountBalance, error) {
	var id string
	var b AccountBalance
	err := row.Scan(&id, &b.Version, &b.Quota, &b.USD, &b.RateSource, &b.At, &b.Reason)
	b.Stale = b.USD != nil && b.Reason != ""
	return id, b, err
}

func BalanceSnapshots(ctx context.Context, q store.Queryer) (map[string]AccountBalance, error) {
	rows, err := q.QueryContext(ctx, balanceSelect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]AccountBalance)
	for rows.Next() {
		id, b, err := scanBalance(rows)
		if err != nil {
			return nil, err
		}
		result[id] = b
	}
	return result, rows.Err()
}

func CachedBalance(ctx context.Context, q store.Queryer, a Account) (AccountBalance, error) {
	_, b, err := scanBalance(q.QueryRowContext(ctx, balanceSelect+" WHERE b.account_id=? AND b.credential_version=?", a.ID, a.Version))
	if errors.Is(err, sql.ErrNoRows) {
		return AccountBalance{Version: a.Version}, nil
	}
	return b, err
}

// SaveCheckinBalance accepts observations only for a committed success with the same
// credentials and route. A late response cannot replace a more recent attempt's reading.
func (c Config) SaveCheckinBalance(ctx context.Context, a Account, attemptID int64, b AccountBalance) error {
	now := c.Now()
	return c.Write(ctx, func(tx *sql.Tx) error {
		if b.USD != nil {
			b.At = new(now.Unix())
		} else {
			previous, err := CachedBalance(ctx, tx, a)
			if err != nil {
				return err
			}
			if previous.USD != nil {
				b.Quota, b.USD, b.RateSource, b.At = previous.Quota, previous.USD, previous.RateSource, previous.At
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO account_balances(account_id,credential_version,attempt_id,quota,usd,rate_source,balance_at,reason)
 SELECT a.id,a.credential_version,t.id,?,?,?,?,? FROM accounts a JOIN runs r ON r.account_id=a.id JOIN attempts t ON t.run_id=r.id
 WHERE a.id=? AND a.credential_version=? AND a.balance_revision=? AND t.id=?
   AND r.submit_version=a.credential_version AND r.state IN ('signed','confirmed')
 ON CONFLICT(account_id) DO UPDATE SET credential_version=excluded.credential_version,attempt_id=excluded.attempt_id,
 quota=excluded.quota,usd=excluded.usd,rate_source=excluded.rate_source,balance_at=excluded.balance_at,reason=excluded.reason
 WHERE account_balances.credential_version<>excluded.credential_version OR account_balances.attempt_id<excluded.attempt_id`,
			b.Quota, b.USD, b.RateSource, b.At, b.Reason, a.ID, a.Version, a.BalanceRevision, attemptID)
		return err
	})
}
