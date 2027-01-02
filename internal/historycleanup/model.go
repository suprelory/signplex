package historycleanup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/service"
	"signplex/internal/store"
)

var (
	ErrBusy           = errors.New("已有清理任务正在执行，请完成后重试")
	ErrPreviewExpired = errors.New("清理预览不存在或已过期，请重新预览")
	ErrChanged        = errors.New("清理设置已更改，请刷新后重试")
)

const batchSize = 500
const previewLifetime = 15 * time.Minute

type Manager struct{ service.Config }

type Scope struct {
	SiteID        string `json:"site_id"`
	AccountID     string `json:"account_id"`
	OlderThanDays int    `json:"older_than_days,omitempty"`
	BeforeDate    string `json:"before_date,omitempty"`
}

type Cutoff struct {
	Timezone string `json:"timezone"`
	Before   string `json:"before_date"`
	Today    string `json:"today"`
}

type Job struct {
	ID                string         `json:"id"`
	Trigger           string         `json:"trigger"`
	State             string         `json:"state"`
	Scope             Scope          `json:"scope"`
	Cutoffs           []Cutoff       `json:"cutoffs"`
	AsOf              int64          `json:"as_of"`
	MaxRunID          int64          `json:"-"`
	Matched           int            `json:"matched"`
	Eligible          int            `json:"eligible"`
	Deleted           int            `json:"deleted"`
	DeliveriesDeleted int            `json:"deliveries_deleted"`
	Skipped           int            `json:"skipped"`
	SkipReasons       map[string]int `json:"skip_reasons"`
	Cursor            int64          `json:"-"`
	CreatedAt         int64          `json:"created_at"`
	StartedAt         *int64         `json:"started_at"`
	FinishedAt        *int64         `json:"finished_at"`
	Error             string         `json:"error_code"`
	Owner             string         `json:"-"`
	LeaseUntil        int64          `json:"-"`
}

const jobSelect = `SELECT id,trigger,state,scope_json,cutoffs_json,as_of,max_run_id,matched,eligible,deleted,deliveries_deleted,skipped,
 skip_reasons_json,cursor,created_at,started_at,finished_at,error_code,COALESCE(lease_owner,''),COALESCE(lease_until,0)
 FROM history_cleanup_jobs`

func readJob(row interface{ Scan(...any) error }) (j Job, err error) {
	var scope, cutoffs, reasons string
	err = row.Scan(&j.ID, &j.Trigger, &j.State, &scope, &cutoffs, &j.AsOf, &j.MaxRunID, &j.Matched, &j.Eligible, &j.Deleted, &j.DeliveriesDeleted, &j.Skipped,
		&reasons, &j.Cursor, &j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.Error, &j.Owner, &j.LeaseUntil)
	if err != nil {
		return
	}
	for _, entry := range []struct {
		raw   string
		value any
	}{{scope, &j.Scope}, {cutoffs, &j.Cutoffs}, {reasons, &j.SkipReasons}} {
		if err = json.Unmarshal([]byte(entry.raw), entry.value); err != nil {
			return
		}
	}
	return
}

func (m Manager) Job(ctx context.Context, id string) (Job, error) {
	return readJob(m.DB.QueryRowContext(ctx, jobSelect+" WHERE id=?", id))
}

type Settings struct {
	Enabled       bool   `json:"enabled"`
	RetentionDays int    `json:"retention_days"`
	Revision      int    `json:"revision"`
	NextRunAt     *int64 `json:"next_run_at"`
	Active        *Job   `json:"active_job"`
	Last          *Job   `json:"last_job"`
}

type SettingsInput struct {
	Enabled       *bool `json:"enabled"`
	RetentionDays int   `json:"retention_days"`
	Revision      int   `json:"revision"`
}

func settings(ctx context.Context, q store.Queryer) (s Settings, err error) {
	err = q.QueryRowContext(ctx, "SELECT enabled,retention_days,revision,next_run_at FROM history_cleanup_settings WHERE id=1").Scan(&s.Enabled, &s.RetentionDays, &s.Revision, &s.NextRunAt)
	if err != nil {
		return
	}
	for _, entry := range []struct {
		suffix string
		dest   **Job
	}{
		{" WHERE state IN ('queued','running') LIMIT 1", &s.Active},
		{" WHERE state IN ('succeeded','failed','canceled') ORDER BY finished_at DESC,created_at DESC,rowid DESC LIMIT 1", &s.Last},
	} {
		j, e := readJob(q.QueryRowContext(ctx, jobSelect+entry.suffix))
		if e == nil {
			*entry.dest = &j
		} else if !errors.Is(e, sql.ErrNoRows) {
			return s, e
		}
	}
	return
}

func (m Manager) Settings(ctx context.Context) (s Settings, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error { s, err = settings(ctx, tx); return err })
	return
}

func (m Manager) SaveSettings(ctx context.Context, input SettingsInput) (s Settings, err error) {
	if input.Enabled == nil || input.RetentionDays < 1 || input.RetentionDays > 36500 {
		return s, service.InvalidInput("请提供自动清理开关，清理天数应为 1 至 36500 的整数")
	}
	err = m.Write(ctx, func(tx *sql.Tx) error {
		old, e := settings(ctx, tx)
		if e != nil {
			return e
		}
		if old.Revision != input.Revision {
			return ErrChanged
		}
		if old.Enabled == *input.Enabled && old.RetentionDays == input.RetentionDays {
			s = old
			return nil
		}
		var next *int64
		if *input.Enabled {
			next = new(m.Now().Unix())
		}
		if _, e = tx.ExecContext(ctx, `UPDATE history_cleanup_settings SET enabled=?,retention_days=?,revision=revision+1,next_run_at=? WHERE id=1`, *input.Enabled, input.RetentionDays, next); e != nil {
			return e
		}
		// Stop an automatic job between batches when its policy changes. A manual
		// job has its own confirmed scope and is independent of this policy.
		if _, e = tx.ExecContext(ctx, `UPDATE history_cleanup_jobs SET state='canceled',finished_at=?,error_code='policy_changed',lease_owner=NULL,lease_until=NULL WHERE trigger='automatic' AND state IN ('queued','running')`, m.Now().Unix()); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM history_cleanup_items WHERE job_id IN (SELECT id FROM history_cleanup_jobs WHERE state='canceled')`); e != nil {
			return e
		}
		s, e = settings(ctx, tx)
		return e
	})
	if err == nil {
		m.CleanupWake.Notify()
	}
	return
}
