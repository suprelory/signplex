package service

import (
	"context"
	"database/sql"
	"encoding/json"
)

// DeleteRunRecords removes execution details after the caller has handled
// notification references. The caller owns both eligibility checks and the tx.
func DeleteRunRecords(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	for _, query := range []string{
		"DELETE FROM verification_tasks WHERE run_id IN (SELECT value FROM json_each(?))",
		"DELETE FROM attempts WHERE run_id IN (SELECT value FROM json_each(?))",
		"DELETE FROM runs WHERE id IN (SELECT value FROM json_each(?))",
	} {
		if _, err := tx.ExecContext(ctx, query, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
