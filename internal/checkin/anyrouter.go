package checkin

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"strconv"
	"time"

	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/service"
)

func (w Runner) testAnyRouter(ctx context.Context, site service.Site, a service.Account, route outbound.Route) (AccountTest, error) {
	query := true
	r := AccountTest{AccountID: a.ID, HasStatusQuery: &query}
	session, f := w.OpenAnyRouterSession(ctx, site, a, route)
	if f != nil {
		r.Status = f.Code
		return r, nil
	}
	defer session.Close(ctx)
	profile, f := session.Profile(ctx)
	r.HTTP = profile.HTTP
	if f != nil {
		r.Status, r.Challenge, r.Endpoint, r.network = f.Code, f.Challenge, anyrouter.ProfilePath, f.Network
		return r, nil
	}
	r.Status, r.SessionValid, r.VerifiedUserID = "session_valid", true, profile.ID
	loc, err := time.LoadLocation(site.Timezone)
	if err != nil {
		return r, err
	}
	r.Day = w.Now().In(loc).Format(time.DateOnly)
	s, f := session.Status(ctx, r.Day, loc)
	r.HTTP, r.Field, r.Value = s.HTTP, s.Field, s.Value
	switch {
	case f != nil:
		r.Status, r.Challenge, r.network = f.Code, f.Challenge, f.Network
		r.Endpoint = anyrouter.CheckinPath
	case s.Signed:
		r.Status = "already_signed"
	default:
		r.Status = "ready"
	}
	return r, nil
}

// Record the preceding read or submission and open the next status attempt in one
// transaction. An interrupted submit can then only be followed by a read for the original target date.
func (w Runner) beginAnyRouterStatus(ctx context.Context, j *claim, previous result) error {
	now := w.Now()
	step, state := "status", "checking"
	if j.verify {
		step, state = "verify", "verifying"
	}
	if j.restore != "" {
		state = j.restore
	}
	err := w.Write(ctx, func(tx *sql.Tx) error {
		if err := requireChange(tx.ExecContext(ctx, `UPDATE runs SET state=?,lease_until=?,updated_at=?,
 submit_ack=MAX(submit_ack,?),duplicate_reply=MAX(duplicate_reply,?),receipt_quota=COALESCE(?,receipt_quota)
 WHERE id=? AND lease_id=? AND lease_until>?`, state, now.Add(90*time.Second).Unix(), now.Unix(), previous.accepted, previous.reason == "duplicate", previous.receiptQuota, j.ID, j.lease, now.Unix())); err != nil {
			return err
		}
		if err := requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=? WHERE id=? AND finished_at IS NULL", now.Unix(), previous.http, previous.reason, j.attempt)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES (?,?,?,?,?)", j.ID, step, j.account.Version, now.Unix(), anyrouter.CheckinPath)
		if err != nil {
			return err
		}
		j.attempt, err = res.LastInsertId()
		return err
	})
	if err == nil {
		if previous.receiptQuota != nil {
			j.receiptQuota = previous.receiptQuota
		}
		previous.state = state
		w.logStep(ctx, *j, j.operation(), previous)
		j.State, j.started = state, now
	}
	return err
}

func (w Runner) anyRouterStatus(ctx context.Context, j *claim, previous result, loc *time.Location) (result, int, error) {
	if err := w.beginAnyRouterStatus(context.WithoutCancel(ctx), j, previous); err != nil {
		return result{}, 0, err
	}
	s, f := j.anyRouterSession.Status(ctx, j.Day, loc)
	s, f, err := turnstileRead(ctx, w, j, anyrouter.QueryPath(j.Day), s, f, func(ctx context.Context) (checkinrule.Status, *outbound.Failure) {
		return j.anyRouterSession.Status(ctx, j.Day, loc)
	})
	if err != nil {
		return result{}, s.HTTP, err
	}
	if f != nil {
		return w.readFailure(*j, f), s.HTTP, nil
	}
	if s.Signed {
		state := "already_signed"
		if j.verify && j.version != nil && !j.duplicate {
			state = "confirmed"
			if j.accepted && *j.version == j.account.Version {
				state = "signed"
			}
		}
		quota := anyRouterQuota(s.Reward)
		if quota == nil && state == "signed" {
			quota = j.receiptQuota
		}
		return result{state: state, http: s.HTTP, record: &newapi.Record{Day: s.Day, Reward: quota}}, s.HTTP, nil
	}
	if j.verify {
		return w.readFailure(*j, &outbound.Failure{Code: "no_record", HTTP: s.HTTP}), s.HTTP, nil
	}
	return result{}, s.HTTP, nil
}

func (w Runner) processAnyRouter(ctx context.Context, j claim) (Run, error) {
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	session, f := w.OpenAnyRouterSession(ctx, j.site, j.account, j.route)
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	defer session.Close(ctx)
	j.anyRouterSession = session
	before, f := session.Profile(ctx)
	before, f, err = turnstileRead(ctx, w, &j, anyrouter.ProfilePath, before, f, session.Profile)
	if err != nil {
		return Run{}, err
	}
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	httpCode := before.HTTP
	var done result
	done, httpCode, err = w.anyRouterStatus(ctx, &j, result{http: httpCode, reason: "session_valid"}, loc)
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, j.ID)
	}
	if err != nil {
		return Run{}, err
	}
	if done.state != "" {
		return w.finishAnyRouter(ctx, j, done)
	}

	blocked, err := w.beginSubmitAt(ctx, &j, httpCode, anyrouter.CheckinPath)
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, j.ID)
	}
	if err != nil {
		return Run{}, err
	}
	if blocked.state != "" {
		return w.finish(ctx, j, blocked)
	}
	receipt, f := session.Submit(ctx)
	if safeTurnstileRejection(f) && w.hasVerification(ctx) {
		retryCtx, blocked, err := w.retryTurnstile(ctx, &j, f, anyrouter.CheckinPath, "")
		if err != nil {
			return Run{}, err
		}
		if blocked.state != "" {
			return w.finish(context.WithoutCancel(ctx), j, blocked)
		}
		receipt, f = session.Submit(retryCtx)
		if safeTurnstileRejection(f) {
			if err := w.rejectTurnstile(context.WithoutCancel(ctx), &j, f); err != nil {
				return Run{}, err
			}
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
		}
	}
	httpCode = receipt.HTTP
	if f != nil && httpCode == 0 && f.Code == "settings_unavailable" {
		o := w.readFailure(j, f)
		o.clearSubmit = true
		return w.finish(context.WithoutCancel(ctx), j, o)
	}
	// A dated receipt must match the target day. An undated duplicate crossing midnight needs independent evidence.
	if f == nil && (receipt.Day != "" && receipt.Day != j.Day || receipt.Day == "" && w.Now().In(loc).Format(time.DateOnly) != j.Day) {
		receipt = anyrouter.Receipt{HTTP: httpCode}
		f = &outbound.Failure{Code: "date_mismatch", HTTP: httpCode}
	}
	o := result{state: "verifying", reason: string(receipt.Outcome), http: httpCode, receiptQuota: anyRouterQuota(receipt.Reward), accepted: receipt.Outcome == anyrouter.Accepted}
	if f != nil {
		o.reason, o.challenge, o.network = f.Code, f.Challenge, f.Network
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	}
	if f != nil && (f.NeedsAction() || f.Code == "forbidden") {
		o.state, o.next = "unknown", nil
	} else if o.next == nil {
		j.verify, j.version, j.accepted, j.duplicate, j.retries = true, &j.account.Version, o.accepted, receipt.Outcome == anyrouter.Duplicate, 0
		o, _, err = w.anyRouterStatus(ctx, &j, o, loc)
		if errors.Is(err, errLease) {
			return get(ctx, w.DB, j.ID)
		}
		if err != nil {
			return Run{}, err
		}
	}
	return w.finishAnyRouter(context.WithoutCancel(ctx), j, o)
}

func (w Runner) finishAnyRouter(ctx context.Context, j claim, o result) (Run, error) {
	var rate *newapi.QuotaRate
	if o.record != nil && o.record.Reward != nil {
		usd := "0"
		if *o.record.Reward != 0 {
			rate = new(w.routerQuotaRate(ctx, j))
			usd, _ = routerUSD(*rate, big.NewInt(*o.record.Reward), anyrouter.Kind+"_default")
		}
		o.rewardValue, o.rewardSource = &usd, quotaUSD
	}
	run, err := w.finish(ctx, j, o)
	if !run.justSucceeded {
		return run, err
	}
	ctx, cancel := postCheckinContext(ctx)
	defer cancel()
	after, failure := j.anyRouterSession.Profile(ctx)
	w.saveRouterBalance(ctx, j, after.Quota, failure, rate)
	return run, err
}

// AnyRouter exposes integer quota through the shared string-valued status contract.
func anyRouterQuota(value *string) *int64 {
	if value == nil {
		return nil
	}
	quota, err := strconv.ParseInt(*value, 10, 64)
	if err != nil {
		return nil
	}
	return &quota
}
