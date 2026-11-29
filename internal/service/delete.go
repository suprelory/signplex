package service

import (
	"context"
	"database/sql"
	"errors"
)

var ErrDeletionBusy = errors.New("站点或账号有任务正在执行，请稍后重试删除")

// Keep all lookups and deletes in one write transaction so a scheduler cannot
// claim a run or add an account between the lease check and the deletion.
func (c Config) DeleteSite(ctx context.Context, id string) error {
	return c.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT id FROM sites WHERE id=?", id).Scan(&id); err != nil {
			return err
		}
		if err := c.deleteAccounts(ctx, tx, id, ""); err != nil {
			return err
		}
		if err := c.removeNotificationSite(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM sites WHERE id=?", id)
		return err
	})
}

func (c Config) DeleteAccount(ctx context.Context, siteID, accountID string) error {
	return c.Write(ctx, func(tx *sql.Tx) error {
		if _, err := AccountInSite(ctx, tx, siteID, accountID); err != nil {
			return err
		}
		return c.deleteAccounts(ctx, tx, siteID, accountID)
	})
}

const deletionScope = `WITH removed_accounts AS (
 SELECT id FROM accounts WHERE site_id=? AND (?='' OR id=?)
), removed_runs AS (
 SELECT id FROM runs WHERE account_id IN (SELECT id FROM removed_accounts)
), affected_batches AS (
 SELECT DISTINCT batch_id FROM notification_batch_members WHERE run_id IN (SELECT id FROM removed_runs)
), affected_targets AS (
 SELECT DISTINCT t.batch_id,t.channel_id FROM notification_batch_targets t
 JOIN notification_batch_members m ON m.batch_id=t.batch_id
 WHERE m.run_id IN (SELECT id FROM removed_runs)
 AND (json_extract(t.filters_json,'$.site_scope')='all'
   OR m.site_id IN (SELECT value FROM json_each(t.filters_json,'$.site_ids')))
), removed_deliveries AS (
 SELECT id FROM notification_deliveries WHERE run_id IN (SELECT id FROM removed_runs)
 OR (kind='batch.summary' AND (batch_id,channel_id) IN (SELECT batch_id,channel_id FROM affected_targets))
) `

func (c Config) deleteAccounts(ctx context.Context, tx *sql.Tx, siteID, accountID string) error {
	now := c.Now()
	var busy bool
	err := tx.QueryRowContext(ctx, deletionScope+`SELECT
 EXISTS(SELECT 1 FROM runs WHERE id IN (SELECT id FROM removed_runs) AND lease_until>?)
 OR EXISTS(SELECT 1 FROM anyrouter_sessions WHERE account_id IN (SELECT id FROM removed_accounts) AND lease_until>?)
 OR EXISTS(SELECT 1 FROM agentrouter_sessions WHERE account_id IN (SELECT id FROM removed_accounts) AND lease_until>?)
 OR EXISTS(SELECT 1 FROM sub2api_sessions WHERE account_id IN (SELECT id FROM removed_accounts) AND lease_until_ms>?)
 OR EXISTS(SELECT 1 FROM notification_deliveries WHERE id IN (SELECT id FROM removed_deliveries) AND state='sending' AND lease_until>?)`,
		siteID, accountID, accountID, now.Unix(), now.Unix(), now.Unix(), now.UnixMilli(), now.Unix()).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrDeletionBusy
	}
	rows, err := tx.QueryContext(ctx, deletionScope+"SELECT batch_id FROM affected_batches", siteID, accountID, accountID)
	if err != nil {
		return err
	}
	var batches []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		batches = append(batches, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Summaries snapshot members selected by each channel. Remove only summaries
	// that included a deleted account; keep other channels' summaries and members.
	for _, query := range []string{
		"UPDATE notification_deliveries SET depends_on=NULL WHERE depends_on IN (SELECT id FROM removed_deliveries)",
		"DELETE FROM notification_delivery_attempts WHERE delivery_id IN (SELECT id FROM removed_deliveries)",
		"DELETE FROM notification_deliveries WHERE id IN (SELECT id FROM removed_deliveries)",
		"DELETE FROM notification_run_changes WHERE run_id IN (SELECT id FROM removed_runs)",
		"DELETE FROM notification_batch_members WHERE run_id IN (SELECT id FROM removed_runs)",
	} {
		if _, err = tx.ExecContext(ctx, deletionScope+query, siteID, accountID, accountID); err != nil {
			return err
		}
	}
	rows, err = tx.QueryContext(ctx, deletionScope+"SELECT id FROM removed_runs", siteID, accountID, accountID)
	if err != nil {
		return err
	}
	var runIDs []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		runIDs = append(runIDs, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if err = DeleteRunRecords(ctx, tx, runIDs); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, deletionScope+"DELETE FROM accounts WHERE id IN (SELECT id FROM removed_accounts)", siteID, accountID, accountID); err != nil {
		return err
	}
	for _, batch := range batches {
		if _, err = tx.ExecContext(ctx, `DELETE FROM notification_batch_targets WHERE batch_id=?
 AND NOT EXISTS(SELECT 1 FROM notification_batch_members WHERE batch_id=?)
 AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE batch_id=?)`, batch, batch, batch); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM notification_batches WHERE id=?
 AND NOT EXISTS(SELECT 1 FROM notification_batch_members WHERE batch_id=?)
 AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE batch_id=?)`, batch, batch, batch); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) removeNotificationSite(ctx context.Context, tx *sql.Tx, siteID string) error {
	// An empty selected scope stays selected and is disabled; it must never turn
	// into an all-sites subscription when its last site is removed.
	rows, err := tx.QueryContext(ctx, `UPDATE notification_channels SET
 filters_json=json_set(filters_json,'$.site_ids',
   (SELECT json_group_array(value) FROM json_each(filters_json,'$.site_ids') WHERE value<>?)),
 enabled=CASE WHEN json_extract(filters_json,'$.site_scope')='selected'
   AND json_array_length(filters_json,'$.site_ids')=1 THEN 0 ELSE enabled END,
 revision=revision+1
 WHERE deleted_at IS NULL AND EXISTS(SELECT 1 FROM json_each(filters_json,'$.site_ids') WHERE value=?)
 RETURNING id`, siteID, siteID)
	if err != nil {
		return err
	}
	var channels []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		channels = append(channels, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, channel := range channels {
		if _, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='canceled',finished_at=?,
 last_error_code='configuration_changed',lease_owner=NULL,lease_until=NULL
 WHERE channel_id=? AND kind='channel.test' AND state IN ('pending','retry_wait','sending','failed')`, c.Now().Unix(), channel); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE notification_delivery_attempts SET finished_at=?,error_code='configuration_changed'
 WHERE finished_at IS NULL AND delivery_id IN (SELECT id FROM notification_deliveries WHERE channel_id=? AND kind='channel.test' AND state='canceled')`, c.Now().Unix(), channel); err != nil {
			return err
		}
	}
	return nil
}
