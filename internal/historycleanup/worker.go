package historycleanup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/diagnostics"
	"signplex/internal/notification"
	"signplex/internal/secret"
	"signplex/internal/service"
)

// Run polls independently of sign-in scheduling. Committed job progress and a
// database lease allow a second process or a restart to pick up unfinished work.
func (m Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := m.Process(ctx); err != nil && ctx.Err() == nil && m.Logger != nil {
			m.Logger.ErrorContext(ctx, "history cleanup failed", diagnostics.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-m.CleanupWake:
		case <-ticker.C:
		}
	}
}

func (m Manager) claim(ctx context.Context) (j Job, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error {
		now := m.Now().Unix()
		// Previews and job metadata are bounded independently of execution history.
		if _, e := tx.ExecContext(ctx, `DELETE FROM history_cleanup_jobs WHERE (state='preview' AND created_at<=?)
 OR (state IN ('succeeded','failed','canceled') AND finished_at<? AND id NOT IN
 (SELECT id FROM history_cleanup_jobs WHERE state IN ('succeeded','failed','canceled') ORDER BY finished_at DESC,created_at DESC,rowid DESC LIMIT 20))`, now-int64(previewLifetime.Seconds()), now-30*86400); e != nil {
			return e
		}
		var e error
		j, e = readJob(tx.QueryRowContext(ctx, jobSelect+" WHERE state IN ('queued','running') LIMIT 1"))
		if errors.Is(e, sql.ErrNoRows) {
			s, e := settings(ctx, tx)
			if e != nil {
				return e
			}
			if !s.Enabled || s.NextRunAt != nil && *s.NextRunAt > now {
				j = Job{}
				return nil
			}
			j, e = m.preview(ctx, tx, Scope{OlderThanDays: s.RetentionDays}, "automatic")
			if e != nil {
				return e
			}
		} else if e != nil {
			return e
		}
		if j.Owner != "" && j.LeaseUntil > now {
			j = Job{}
			return nil
		}
		j.Owner = secret.ID()
		j.LeaseUntil = now + 60
		j.State = "running"
		if j.StartedAt == nil {
			j.StartedAt = &now
		}
		_, e = tx.ExecContext(ctx, `UPDATE history_cleanup_jobs SET state='running',started_at=COALESCE(started_at,?),lease_owner=?,lease_until=? WHERE id=?`, now, j.Owner, j.LeaseUntil, j.ID)
		return e
	})
	return
}

func (m Manager) Process(ctx context.Context) error {
	j, err := m.claim(ctx)
	if err != nil || j.ID == "" {
		return err
	}
	for ctx.Err() == nil {
		done, e := m.processBatch(ctx, j.ID, j.Owner)
		if e != nil {
			if ctx.Err() != nil {
				break
			}
			persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			finishErr := m.finishFailure(persist, j)
			cancel()
			return errors.Join(e, finishErr)
		}
		if done {
			return nil
		}
	}
	// Graceful shutdown releases ownership without losing committed batches.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = m.DB.ExecContext(persist, "UPDATE history_cleanup_jobs SET lease_owner=NULL,lease_until=NULL WHERE id=? AND lease_owner=?", j.ID, j.Owner)
	return err
}

func (m Manager) processBatch(ctx context.Context, id, owner string) (done bool, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error {
		j, e := readJob(tx.QueryRowContext(ctx, jobSelect+" WHERE id=?", id))
		if e != nil {
			return e
		}
		now := m.Now()
		if j.State != "running" || j.Owner != owner || j.LeaseUntil <= now.Unix() {
			done = true
			return nil
		}
		rows, e := tx.QueryContext(ctx, "SELECT run_id FROM history_cleanup_items WHERE job_id=? AND run_id>? ORDER BY run_id LIMIT ?", id, j.Cursor, batchSize)
		if e != nil {
			return e
		}
		var ids []int64
		for rows.Next() {
			var run int64
			if e = rows.Scan(&run); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, run)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if len(ids) == 0 {
			if j.Trigger == "automatic" {
				// Deliveries can have no run or site. Use the job's fixed start time
				// and exclude already hidden history when resuming between batches.
				before := j.AsOf - int64(j.Scope.OlderThanDays)*86400
				n, err := notification.CleanupDeliveryHistory(ctx, tx, before, now.Unix(), batchSize)
				if err != nil {
					return err
				}
				if n > 0 {
					_, err = tx.ExecContext(ctx, "UPDATE history_cleanup_jobs SET deliveries_deleted=deliveries_deleted+?,lease_until=? WHERE id=?", n, now.Add(time.Minute).Unix(), id)
					return err
				}
				if _, e = tx.ExecContext(ctx, "UPDATE history_cleanup_settings SET next_run_at=? WHERE id=1 AND enabled=1", now.Add(24*time.Hour).Unix()); e != nil {
					return e
				}
			}
			if _, e = tx.ExecContext(ctx, "DELETE FROM history_cleanup_items WHERE job_id=?", id); e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, "UPDATE history_cleanup_jobs SET state='succeeded',finished_at=?,lease_owner=NULL,lease_until=NULL WHERE id=?", now.Unix(), id); e != nil {
				return e
			}
			done = true
			return nil
		}
		raw, _ := json.Marshal(ids)
		query, args := selection(j, now, string(raw))
		rows, e = tx.QueryContext(ctx, query+" SELECT id,protection FROM candidates ORDER BY id", args...)
		if e != nil {
			return e
		}
		var remove []int64
		found := 0
		for rows.Next() {
			var run int64
			var reason string
			if e = rows.Scan(&run, &reason); e != nil {
				rows.Close()
				return e
			}
			found++
			if reason == "" {
				remove = append(remove, run)
			} else {
				j.Skipped++
				j.SkipReasons[reason]++
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if missing := len(ids) - found; missing > 0 {
			j.Skipped += missing
			j.SkipReasons["changed"] += missing
		}
		if e = deleteHistory(ctx, tx, remove); e != nil {
			return e
		}
		j.Deleted += len(remove)
		reasons, _ := json.Marshal(j.SkipReasons)
		_, e = tx.ExecContext(ctx, `UPDATE history_cleanup_jobs SET cursor=?,deleted=?,skipped=?,skip_reasons_json=?,lease_until=? WHERE id=?`, ids[len(ids)-1], j.Deleted, j.Skipped, string(reasons), now.Add(time.Minute).Unix(), id)
		return e
	})
	return
}

func deleteHistory(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT batch_id FROM notification_batch_members WHERE run_id IN (SELECT value FROM json_each(?))", string(raw))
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
	// A delivery may finish long after its run. Only detach the optional link here.
	for _, query := range []string{
		"UPDATE notification_deliveries SET run_id=NULL WHERE run_id IN (SELECT value FROM json_each(?))",
		"DELETE FROM notification_run_changes WHERE run_id IN (SELECT value FROM json_each(?))",
		"DELETE FROM notification_batch_members WHERE run_id IN (SELECT value FROM json_each(?))",
	} {
		if _, err := tx.ExecContext(ctx, query, string(raw)); err != nil {
			return err
		}
	}
	if err := service.DeleteRunRecords(ctx, tx, ids); err != nil {
		return err
	}
	// A closed batch can be reclaimed once neither members nor delivery snapshots reference it.
	batchJSON, _ := json.Marshal(batches)
	for _, query := range []string{
		`DELETE FROM notification_batch_targets WHERE batch_id IN (SELECT b.id FROM notification_batches b WHERE b.id IN (SELECT value FROM json_each(?)) AND b.closed_at IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM notification_batch_members WHERE batch_id=b.id) AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE batch_id=b.id))`,
		`DELETE FROM notification_batches AS b WHERE id IN (SELECT value FROM json_each(?)) AND closed_at IS NOT NULL AND NOT EXISTS(SELECT 1 FROM notification_batch_members WHERE batch_id=b.id)
 AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE batch_id=b.id)`,
	} {
		if _, err := tx.ExecContext(ctx, query, string(batchJSON)); err != nil {
			return err
		}
	}
	return nil
}

func (m Manager) finishFailure(ctx context.Context, j Job) error {
	return m.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE history_cleanup_jobs SET state='failed',finished_at=?,error_code='cleanup_failed',lease_owner=NULL,lease_until=NULL WHERE id=? AND state='running' AND lease_owner=?`, m.Now().Unix(), j.ID, j.Owner)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM history_cleanup_items WHERE job_id=?", j.ID); err != nil {
			return err
		}
		if j.Trigger == "automatic" {
			_, err = tx.ExecContext(ctx, "UPDATE history_cleanup_settings SET next_run_at=? WHERE id=1 AND enabled=1", m.Now().Add(5*time.Minute).Unix())
		}
		return err
	})
}
