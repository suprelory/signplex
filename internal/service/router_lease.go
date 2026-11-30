package service

import (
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

const sessionLeaseSeconds = 45

const sessionFence = ` WHERE account_id=? AND owner=? AND revision=? AND lease_until>? AND
 EXISTS(SELECT 1 FROM accounts WHERE id=account_id AND credential_version=?)`
