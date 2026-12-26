package historycleanup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/secret"
	"signplex/internal/service"
)

func (s Scope) validate(ctx context.Context, tx *sql.Tx) error {
	if (s.OlderThanDays != 0) == (s.BeforeDate != "") {
		return service.InvalidInput("请选择清理天数或截止日期中的一项")
	}
	if s.OlderThanDays < 0 || s.OlderThanDays > 36500 {
		return service.InvalidInput("清理天数应为 1 至 36500 的整数")
	}
	if s.BeforeDate != "" {
		if day, e := time.Parse(time.DateOnly, s.BeforeDate); e != nil || day.Format(time.DateOnly) != s.BeforeDate {
			return service.InvalidInput("截止日期应为 YYYY-MM-DD 格式")
		}
	}
	if s.AccountID != "" {
		if s.SiteID == "" {
			return service.InvalidInput("选择账号时必须同时指定所属站点")
		}
		_, err := service.AccountInSite(ctx, tx, s.SiteID, s.AccountID)
		return err
	}
	if s.SiteID != "" {
		var id string
		return tx.QueryRowContext(ctx, "SELECT id FROM sites WHERE id=?", s.SiteID).Scan(&id)
	}
	return nil
}

func (m Manager) Preview(ctx context.Context, scope Scope) (j Job, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error { j, err = m.preview(ctx, tx, scope, "manual"); return err })
	return
}

func (m Manager) preview(ctx context.Context, tx *sql.Tx, scope Scope, trigger string) (j Job, err error) {
	if err = scope.validate(ctx, tx); err != nil {
		return
	}
	now := m.Now()
	j = Job{ID: secret.ID(), Trigger: trigger, State: "preview", Scope: scope, AsOf: now.Unix(), CreatedAt: now.Unix(), Cutoffs: []Cutoff{}, SkipReasons: map[string]int{}}
	if err = tx.QueryRowContext(ctx, "SELECT last_run_id FROM settings WHERE id=1").Scan(&j.MaxRunID); err != nil {
		return
	}
	rows, e := tx.QueryContext(ctx, `SELECT timezone FROM sites WHERE (?='' OR id=?)
 UNION SELECT r.timezone FROM runs r JOIN accounts a ON a.id=r.account_id WHERE (?='' OR a.site_id=?) AND (?='' OR a.id=?)`, scope.SiteID, scope.SiteID, scope.SiteID, scope.SiteID, scope.AccountID, scope.AccountID)
	if e != nil {
		return j, e
	}
	for rows.Next() {
		var zone string
		if err = rows.Scan(&zone); err != nil {
			break
		}
		loc, e := time.LoadLocation(zone)
		if e != nil {
			err = e
			break
		}
		day := now.In(loc)
		before := scope.BeforeDate
		if before == "" {
			before = day.AddDate(0, 0, -scope.OlderThanDays).Format(time.DateOnly)
		}
		j.Cutoffs = append(j.Cutoffs, Cutoff{Timezone: zone, Before: before, Today: day.Format(time.DateOnly)})
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return
	}
	query, args := selection(j, now, "")
	rows, err = tx.QueryContext(ctx, query+" SELECT protection,COUNT(*) FROM candidates GROUP BY protection", args...)
	if err != nil {
		return
	}
	for rows.Next() {
		var reason string
		var count int
		if err = rows.Scan(&reason, &count); err != nil {
			break
		}
		j.Matched += count
		if reason == "" {
			j.Eligible += count
		} else {
			j.Skipped += count
			j.SkipReasons[reason] = count
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return
	}
	scopeJSON, _ := json.Marshal(j.Scope)
	cutoffsJSON, _ := json.Marshal(j.Cutoffs)
	reasonsJSON, _ := json.Marshal(j.SkipReasons)
	_, err = tx.ExecContext(ctx, `INSERT INTO history_cleanup_jobs(id,trigger,state,scope_json,cutoffs_json,as_of,max_run_id,matched,eligible,skipped,skip_reasons_json,created_at)
 VALUES(?,?,'preview',?,?,?,?,?,?,?,?,?)`, j.ID, j.Trigger, string(scopeJSON), string(cutoffsJSON), j.AsOf, j.MaxRunID, j.Matched, j.Eligible, j.Skipped, string(reasonsJSON), j.CreatedAt)
	if err != nil {
		return
	}
	// Snapshot only eligible IDs, not a moving date filter. Confirmation can
	// shrink this set when a worker claims a record, but never expand it.
	_, err = tx.ExecContext(ctx, query+" INSERT INTO history_cleanup_items(job_id,run_id) SELECT ?,id FROM candidates WHERE protection=''", append(args, j.ID)...)
	return
}

// Timezone arithmetic is performed in Go, including DST. SQL receives concrete
// dates; SQLite's host-local time functions never determine a site's business day.
func selection(j Job, now time.Time, onlyItems string) (string, []any) {
	cutoffs := append([]Cutoff(nil), j.Cutoffs...)
	for i := range cutoffs {
		if loc, err := time.LoadLocation(cutoffs[i].Timezone); err == nil {
			cutoffs[i].Today = now.In(loc).Format(time.DateOnly)
		}
	}
	raw, _ := json.Marshal(cutoffs)
	query := `WITH bounds AS (
 SELECT json_extract(value,'$.timezone') zone,json_extract(value,'$.before_date') cutoff,json_extract(value,'$.today') today FROM json_each(?)
), candidates AS (
 SELECT r.id,CASE
 WHEN r.target_day>=rb.today OR r.target_day>=sb.today THEN 'current_day'
 WHEN COALESCE(r.lease_until,0)>? OR COALESCE(k.lease_until,0)>? OR COALESCE(g.lease_until,0)>? OR COALESCE(p.lease_until_ms,0)>? THEN 'running'
 WHEN r.state IN ('pending','checking','submitting','verifying')
 OR (r.next_try_at IS NOT NULL AND r.state NOT IN ('failed','needs_action','unknown','expired')) THEN 'unfinished'
 WHEN EXISTS(SELECT 1 FROM notification_run_changes WHERE run_id=r.id AND processed_at IS NULL)
 OR EXISTS(SELECT 1 FROM notification_batch_members m JOIN notification_batches b ON b.id=m.batch_id WHERE m.run_id=r.id AND b.closed_at IS NULL)
 OR EXISTS(SELECT 1 FROM notification_deliveries d WHERE d.run_id=r.id AND d.state IN ('pending','sending','retry_wait'))
 OR EXISTS(SELECT 1 FROM notification_batch_members m JOIN notification_deliveries d ON d.batch_id=m.batch_id WHERE m.run_id=r.id AND d.kind='batch.summary' AND d.state IN ('pending','sending','retry_wait')) THEN 'notifications'
 ELSE '' END protection
 FROM runs r JOIN accounts a ON a.id=r.account_id JOIN sites s ON s.id=a.site_id
 JOIN bounds rb ON rb.zone=r.timezone JOIN bounds sb ON sb.zone=s.timezone
 LEFT JOIN anyrouter_sessions k ON k.account_id=a.id LEFT JOIN agentrouter_sessions g ON g.account_id=a.id
 LEFT JOIN sub2api_sessions p ON p.account_id=a.id
 WHERE (?='' OR a.site_id=?) AND (?='' OR a.id=?) AND r.id<=? AND r.target_day<rb.cutoff`
	args := []any{string(raw), now.Unix(), now.Unix(), now.Unix(), now.UnixMilli(), j.Scope.SiteID, j.Scope.SiteID, j.Scope.AccountID, j.Scope.AccountID, j.MaxRunID}
	if onlyItems != "" {
		query += " AND r.id IN (SELECT value FROM json_each(?))"
		args = append(args, onlyItems)
	}
	return query + ") ", args
}

func (m Manager) Start(ctx context.Context, id string) (j Job, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error {
		var e error
		j, e = readJob(tx.QueryRowContext(ctx, jobSelect+" WHERE id=? AND trigger='manual'", id))
		if errors.Is(e, sql.ErrNoRows) {
			return ErrPreviewExpired
		}
		if e != nil {
			return e
		}
		if j.State != "preview" {
			return nil
		}
		if m.Now().Unix() >= j.CreatedAt+int64(previewLifetime.Seconds()) {
			return ErrPreviewExpired
		}
		if j.Eligible == 0 {
			return service.InvalidInput("没有可以清理的记录")
		}
		var busy bool
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM history_cleanup_jobs WHERE state IN ('queued','running'))").Scan(&busy); e != nil {
			return e
		}
		if busy {
			return ErrBusy
		}
		_, e = tx.ExecContext(ctx, "UPDATE history_cleanup_jobs SET state='queued' WHERE id=?", j.ID)
		j.State = "queued"
		return e
	})
	if err == nil && j.State == "queued" {
		m.CleanupWake.Notify()
	}
	return
}
