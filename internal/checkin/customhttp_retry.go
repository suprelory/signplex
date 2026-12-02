package checkin

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"signplex/internal/customhttp"
	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/service"
)

// Retry restarts the complete flow for this daily task, using the current rules
// and credentials. The claim transaction still fences concurrent executions.
func (w Runner) Retry(ctx context.Context, id int64) (Run, error) {
	r, err := get(ctx, w.DB, id)
	if err != nil {
		return r, err
	}
	if r.SiteKind != customhttp.Kind {
		return r, service.InvalidInput("仅自定义 HTTP 任务支持重新签到")
	}
	return w.process(ctx, id, "manual", nil, nil)
}

func customRetryable(f *outbound.Failure) bool {
	if f.Code == "verification_failed" || f.Code == "http_error" && (f.HTTP == 408 || f.HTTP == 425) {
		return true
	}
	if f.NeedsAction() {
		return false
	}
	if f.Temporary() {
		return true
	}
	switch f.Code {
	case "interrupted", "no_record", "submit_unconfirmed", "invalid_response", "business_error", "verification_timeout", "verification_unavailable":
		return true
	}
	return false
}

func (w Runner) customFailure(j claim, f *outbound.Failure) result {
	o := result{state: "failed", reason: f.Code, http: f.HTTP, challenge: f.Challenge, detail: f.Detail, network: f.Network, tries: j.retries + 1}
	if j.verify {
		// Inspection neither consumes the execution budget nor changes an already
		// scheduled retry. Its own outcome remains visible in request history.
		o.state, o.reason, o.attemptReason = j.restore, j.priorReason, f.Code
		o.tries, o.next, o.notBefore = j.retries, j.NextTry, j.RetryNotBefore
		return o
	}
	if f.RetryAfter > 0 {
		o.notBefore = new(w.Now().Add(f.RetryAfter).Unix())
	}
	if customRetryable(f) && o.tries < 3 {
		delay := time.Minute
		if o.tries > 1 {
			delay = 5 * time.Minute
		}
		next := w.Now().Add(max(delay, f.RetryAfter))
		loc, err := time.LoadLocation(j.Timezone)
		if err == nil && next.In(loc).Format(time.DateOnly) == j.Day {
			o.next = new(next.Unix())
		}
	}
	return o
}

func (w Runner) stopCustomHTTP(ctx context.Context, tx *sql.Tx, j *claim, o result) error {
	j.State, j.Reason, j.NextTry, j.retries, j.RetryNotBefore = o.state, o.reason, o.next, o.tries, o.notBefore
	j.RetryCount = j.retries
	_, err := tx.ExecContext(ctx, `UPDATE runs SET state=?,reason=NULLIF(?,''),next_try_at=?,retry_count=?,retry_not_before=?,lease_id=NULL,lease_until=NULL,updated_at=? WHERE id=?`, o.state, o.reason, o.next, o.tries, o.notBefore, w.Now().Unix(), j.ID)
	return err
}

// Called within the ordinary claim transaction, after its completed/active
// lease checks. Submission history never implies read-only execution here.
func (w Runner) claimCustomHTTP(ctx context.Context, tx *sql.Tx, j *claim, mode string) error {
	var err error
	j.account, err = service.AccountByID(ctx, tx, j.AccountID)
	if err != nil {
		return err
	}
	j.site, err = service.SiteByID(ctx, tx, j.SiteID)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return err
	}
	j.verify = mode == "verify"
	now := w.Now()
	if _, err = tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,result_code='interrupted' WHERE run_id=? AND finished_at IS NULL", now.Unix(), j.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE verification_tasks SET finished_at=?,result_code='interrupted' WHERE run_id=? AND finished_at IS NULL", now.Unix(), j.ID); err != nil {
		return err
	}
	if !j.account.Enabled || !j.site.Enabled {
		return w.stopCustomHTTP(ctx, tx, j, result{state: "failed", reason: "paused", tries: j.retries})
	}
	if !j.verify && now.In(loc).Format(time.DateOnly) != j.Day {
		return w.stopCustomHTTP(ctx, tx, j, result{state: "failed", reason: "past_day", tries: j.retries})
	}
	if !j.verify && j.RetryNotBefore != nil && *j.RetryNotBefore > now.Unix() {
		return nil
	}
	if mode == "auto" && (j.NextTry != nil && *j.NextTry > now.Unix() || j.State == "failed" && j.NextTry == nil) {
		return nil
	}
	if mode == "auto" && (j.State == "checking" || j.State == "submitting") {
		// Count a crashed execution once, then wait before opening another one.
		return w.stopCustomHTTP(ctx, tx, j, w.customFailure(*j, &outbound.Failure{Code: "interrupted"}))
	}
	if j.verify {
		j.restore = j.State
	} else {
		if mode != "auto" {
			j.retries = 0
		}
		j.ExecutionCount++
		j.version, j.accepted, j.duplicate = nil, false, false
		// Only the latest execution owns these mutable receipt fields. Every
		// previous request and its configuration snapshot remain in attempts.
		if _, err = tx.ExecContext(ctx, `UPDATE runs SET submit_version=NULL,verify_config=NULL,submit_ack=0,duplicate_reply=0,receipt_quota=NULL,reward_quota=NULL,reward_value=NULL,reward_source=NULL,remote_day=NULL,retry_not_before=NULL WHERE id=?`, j.ID); err != nil {
			return err
		}
	}
	j.lease, j.triggerMode = secret.ID(), mode
	state, step, execution := "checking", "status", j.ExecutionCount
	if j.verify {
		state, step, execution = j.restore, "verify", 0
	}
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET state=?,lease_id=?,lease_until=?,next_try_at=?,retry_count=?,execution_count=?,updated_at=? WHERE id=?`, state, j.lease, now.Add(90*time.Second).Unix(), j.NextTry, j.retries, j.ExecutionCount, now.Unix(), j.ID); err != nil {
		return err
	}
	// The old scheduled time is needed by read-only inspection, but an active
	// execution no longer represents a waiting retry.
	if !j.verify {
		if _, err = tx.ExecContext(ctx, "UPDATE runs SET next_try_at=NULL WHERE id=?", j.ID); err != nil {
			return err
		}
	}
	j.State = state
	endpoint := ""
	if j.site.CustomHTTP.Status != nil {
		endpoint = j.site.CustomHTTP.Status.Request.Path
	}
	config, err := json.Marshal(j.site.CustomHTTP)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint,execution_no,trigger_mode,config_revision,request_config) VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?)`, j.ID, step, j.account.Version, now.Unix(), endpoint, execution, mode, j.site.ConfigRevision, string(config))
	if err != nil {
		return err
	}
	j.attempt, err = res.LastInsertId()
	return err
}
