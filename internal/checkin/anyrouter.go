package checkin

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"strings"
	"time"

	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/service"
)

func (w Runner) testAnyRouter(ctx context.Context, site service.Site, a service.Account, route outbound.Route) (AccountTest, error) {
	query := site.AnyRouter.StatusPath != ""
	r := AccountTest{AccountID: a.ID, HasStatusQuery: &query}
	session, f := w.OpenAnyRouterSession(ctx, site, a, route)
	if f != nil {
		r.Status = f.Code
		return r, nil
	}
	defer session.Close(ctx)
	r.HTTP, f = session.PrepareProtection(ctx)
	if f != nil {
		r.Status, r.Challenge, r.Endpoint, r.network = f.Code, f.Challenge, anyrouter.ProtectionPath, f.Network
		return r, nil
	}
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
	if query {
		s, f := session.Status(ctx, *site.AnyRouter, r.Day, loc)
		r.HTTP, r.Field, r.Value = s.HTTP, s.Field, s.Value
		switch {
		case f != nil:
			r.Status, r.Challenge, r.network = f.Code, f.Challenge, f.Network
			r.Endpoint, _, _ = strings.Cut(site.AnyRouter.StatusPath, "?")
		case s.Signed:
			r.Status = "already_signed"
		default:
			r.Status = "ready"
		}
	}
	return r, nil
}

// Record the preceding read or submission and open the next status attempt in one
// transaction. An interrupted submit can then only be followed by a read from the snapshot.
func (w Runner) beginAnyRouterStatus(ctx context.Context, j *claim, previous result) error {
	endpoint, _, _ := strings.Cut(j.site.AnyRouter.StatusPath, "?")
	return w.beginAnyRouterRead(ctx, j, previous, endpoint)
}

func (w Runner) beginAnyRouterRead(ctx context.Context, j *claim, previous result, endpoint string) error {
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
 submit_ack=MAX(submit_ack,?),duplicate_reply=MAX(duplicate_reply,?),reward_source=CASE WHEN reward_value IS NULL AND ? IS NOT NULL THEN NULLIF(?,'') ELSE reward_source END,
 reward_value=COALESCE(reward_value,?) WHERE id=? AND lease_id=? AND lease_until>?`, state, now.Add(90*time.Second).Unix(), now.Unix(), previous.accepted, previous.reason == "duplicate", previous.rewardValue, previous.rewardSource, previous.rewardValue, j.ID, j.lease, now.Unix())); err != nil {
			return err
		}
		if err := requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=? WHERE id=? AND finished_at IS NULL", now.Unix(), previous.http, previous.reason, j.attempt)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES (?,?,?,?,?)", j.ID, step, j.account.Version, now.Unix(), endpoint)
		if err != nil {
			return err
		}
		j.attempt, err = res.LastInsertId()
		return err
	})
	if err == nil {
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
	s, f := j.anyRouterSession.Status(ctx, *j.site.AnyRouter, j.Day, loc)
	s, f, err := turnstileRead(ctx, w, j, checkinrule.StatusPath(j.site.AnyRouter.StatusPath, j.Day), s, f, func(ctx context.Context) (checkinrule.Status, *outbound.Failure) {
		return j.anyRouterSession.Status(ctx, *j.site.AnyRouter, j.Day, loc)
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
			if j.accepted {
				state = "signed"
			}
		}
		return result{state: state, day: s.Day, http: s.HTTP, rewardValue: s.Reward, rewardSource: "status"}, s.HTTP, nil
	}
	if j.verify {
		return w.readFailure(*j, &outbound.Failure{Code: "no_record", HTTP: s.HTTP}), s.HTTP, nil
	}
	return result{}, s.HTTP, nil
}

func (w Runner) processAnyRouter(ctx context.Context, j claim) (Run, error) {
	cfg := j.site.AnyRouter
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
	protectionHTTP, f := session.PrepareProtection(ctx)
	if f != nil {
		o := w.readFailure(j, f)
		o.http = protectionHTTP
		return w.finish(ctx, j, o)
	}
	if err := w.beginAnyRouterRead(ctx, &j, result{http: protectionHTTP, reason: "protection_ready"}, anyrouter.ProfilePath); err != nil {
		if errors.Is(err, errLease) {
			return get(ctx, w.DB, j.ID)
		}
		return Run{}, err
	}
	before, f := session.Profile(ctx)
	before, f, err = turnstileRead(ctx, w, &j, anyrouter.ProfilePath, before, f, session.Profile)
	if err != nil {
		return Run{}, err
	}
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	httpCode := before.HTTP
	if cfg.StatusPath != "" {
		var done result
		done, httpCode, err = w.anyRouterStatus(ctx, &j, result{http: httpCode, reason: "session_valid"}, loc)
		if errors.Is(err, errLease) {
			return get(ctx, w.DB, j.ID)
		}
		if err != nil {
			return Run{}, err
		}
		if done.state != "" {
			return w.finishAnyRouter(ctx, j, done, nil, loc)
		}
	}

	var receipt anyrouter.Receipt
	paths := []string{anyrouter.SignInPath, anyrouter.CheckinPath}
	for i, path := range paths {
		blocked, err := w.beginSubmitAt(ctx, &j, httpCode, path)
		if errors.Is(err, errLease) {
			return get(ctx, w.DB, j.ID)
		}
		if err != nil {
			return Run{}, err
		}
		if blocked.state != "" {
			if i > 0 {
				blocked.http = httpCode
			}
			return w.finish(ctx, j, blocked)
		}
		receipt, f = session.Submit(ctx, path, cfg.RewardField)
		if safeTurnstileRejection(f) && w.hasVerification(ctx) {
			retryCtx, blocked, err := w.retryTurnstile(ctx, &j, f, path, "")
			if err != nil {
				return Run{}, err
			}
			if blocked.state != "" {
				return w.finish(context.WithoutCancel(ctx), j, blocked)
			}
			receipt, f = session.Submit(retryCtx, path, cfg.RewardField)
			if safeTurnstileRejection(f) {
				if err := w.rejectTurnstile(context.WithoutCancel(ctx), &j, f); err != nil {
					return Run{}, err
				}
				return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
			}
		}
		httpCode = receipt.HTTP
		// These two failures occur locally, before the primary request can reach the transport.
		if i == 0 && f != nil && httpCode == 0 && (f.Code == "cookie_missing" || f.Code == "settings_unavailable") {
			o := w.readFailure(j, f)
			o.clearSubmit = true
			return w.finish(context.WithoutCancel(ctx), j, o)
		}
		if f == nil || f.Code != "endpoint_missing" {
			break
		}
		if i == len(paths)-1 {
			return w.finish(ctx, j, result{state: "needs_action", reason: "checkin_unavailable", http: httpCode})
		}
	}
	// An undated success or duplicate receipt received across midnight cannot establish the target day.
	if f == nil && w.Now().In(loc).Format(time.DateOnly) != j.Day {
		receipt = anyrouter.Receipt{HTTP: httpCode}
		f = &outbound.Failure{Code: "date_mismatch", HTTP: httpCode}
	}
	o := result{state: "verifying", reason: string(receipt.Outcome), http: httpCode, rewardValue: receipt.Reward, rewardSource: "receipt", accepted: receipt.Outcome == anyrouter.Accepted}
	if f != nil {
		o.reason, o.challenge, o.network = f.Code, f.Challenge, f.Network
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	}
	if cfg.StatusPath == "" {
		switch receipt.Outcome {
		case anyrouter.Accepted:
			o.state, o.reason, o.day = "signed", "", j.Day
		case anyrouter.CompletionOnly:
			o.state, o.day = "confirmed", j.Day
		case anyrouter.Duplicate:
			o.state, o.day = "already_signed", j.Day
		default:
			o.state, o.next = "unknown", nil
		}
	} else if f != nil && (f.NeedsAction() || f.Code == "forbidden") {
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
	return w.finishAnyRouter(context.WithoutCancel(ctx), j, o, &before, loc)
}

func (w Runner) finishAnyRouter(ctx context.Context, j claim, o result, before *anyrouter.Profile, loc *time.Location) (Run, error) {
	run, err := w.finish(ctx, j, o)
	if !run.justSucceeded {
		return run, err
	}
	ctx, cancel := postCheckinContext(ctx)
	defer cancel()
	after, failure := j.anyRouterSession.Profile(ctx)
	rate := w.saveRouterBalance(ctx, j, after.Quota, failure)
	if failure == nil && before != nil && run.NewlySigned && run.RewardValue == nil {
		w.estimateReward(ctx, &run, j, rate, *before, after, loc)
	}
	return run, err
}

func (w Runner) estimateReward(ctx context.Context, run *Run, j claim, rate newapi.QuotaRate, before, after anyrouter.Profile, loc *time.Location) {
	if before.Quota == nil || before.Used == nil || *before.Used < 0 || after.ID != before.ID || after.Quota == nil || after.Used == nil || *after.Used < *before.Used || w.Now().In(loc).Format(time.DateOnly) != j.Day {
		return
	}
	delta := new(big.Int).Sub(big.NewInt(*after.Quota), big.NewInt(*before.Quota))
	used := new(big.Int).Sub(big.NewInt(*after.Used), big.NewInt(*before.Used))
	delta.Add(delta, used)
	if delta.Sign() <= 0 {
		return
	}
	usd, _ := routerUSD(rate, delta, "anyrouter_default")
	err := w.Write(ctx, func(tx *sql.Tx) error {
		if err := j.anyRouterSession.Fence(ctx, tx); err != nil {
			return err
		}
		return requireChange(tx.ExecContext(ctx, `UPDATE runs SET reward_value=?,reward_source='balance_estimate_usd' WHERE id=? AND state='signed' AND submit_version=? AND reward_value IS NULL`, usd, run.ID, j.account.Version))
	})
	if err == nil {
		run.RewardValue, run.RewardSource = &usd, "balance_estimate_usd"
	}
}
