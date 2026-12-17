package service

import (
	"context"
	"database/sql"
	"errors"

	"signplex/internal/outbound"
)

func sessionFailure(code string) *outbound.Failure { return &outbound.Failure{Code: code} }

func sessionWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return sessionFailure("credential_changed")
	}
	return err
}
func sessionError(err error) *outbound.Failure {
	if err == nil {
		return nil
	}
	var f *outbound.Failure
	if errors.As(err, &f) {
		return f
	}
	return sessionFailure("session_unavailable")
}

// Recheck the address in the lease transaction, including after waiting for another session.
func routerAccount(ctx context.Context, tx *sql.Tx, site Site, a Account) (Account, error) {
	current, err := scanAccount(tx.QueryRowContext(ctx, accountSelect+`
 WHERE id=? AND site_id=(SELECT id FROM sites WHERE id=? AND base_url=?)`, a.ID, site.ID, site.BaseURL))
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, sessionFailure("config_changed")
	}
	if err == nil && current.Version != a.Version {
		return Account{}, sessionFailure("credential_changed")
	}
	return current, err
}

const sessionLeaseSeconds = 45

const sessionFence = ` WHERE account_id=? AND owner=? AND revision=? AND lease_until>? AND
 EXISTS(SELECT 1 FROM accounts WHERE id=account_id AND credential_version=?)`
