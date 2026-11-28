package checkin

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"strings"
	"time"

	"signplex/internal/anyrouter"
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
	profile, f := session.Profile(ctx)
	r.HTTP = profile.HTTP
	if f != nil {
		r.Status, r.Challenge, r.Endpoint = f.Code, f.Challenge, anyrouter.ProfilePath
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
			r.Status, r.Challenge = f.Code, f.Challenge
			r.Endpoint, _, _ = strings.Cut(site.AnyRouter.StatusPath, "?")
		case s.Signed:
			r.Status = "already_signed"
		default:
			r.Status = "ready"
		}
	}
	return r, nil
}

func (w Runner) routerUSD(ctx context.Context, base string, route outbound.Route, n *big.Int, defaultSource string) (string, string) {
	client := w.Client
	if client == nil {
		client = newapi.New(nil, w.UserAgent)
	}
	if usd, ok := client.Via(route).ConvertQuota(ctx, base, n); ok {
		return usd, "site"
	}
	return new(big.Rat).SetFrac(n, big.NewInt(500000)).FloatString(6), defaultSource
}

func (w Runner) AnyRouterBalance(ctx context.Context, s service.Site, a service.Account, route outbound.Route) (*int64, string, string, *outbound.Failure) {
	session, f := w.OpenAnyRouterSession(ctx, s, a, route)
	if f != nil {
		return nil, "", "", f
	}
	defer session.Close(ctx)
	p, f := session.Profile(ctx)
	if f != nil {
		return nil, "", "", f
	}
	if p.Quota == nil {
		return nil, "", "", &outbound.Failure{Code: "invalid_response", HTTP: p.HTTP}
	}
	usd, source := w.routerUSD(ctx, s.BaseURL, route, big.NewInt(*p.Quota), "anyrouter_default")
	return p.Quota, usd, source, nil
}

// Record the preceding read or submission and open the next status attempt in one
// transaction. An interrupted submit can then only be followed by a read from the snapshot.
func (w Runner) beginAnyRouterStatus(ctx context.Context, j *claim, previous result) error {
	now := w.Now()
	endpoint, _, _ := strings.Cut(j.site.AnyRouter.StatusPath, "?")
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
		j.State, j.started = state, now
	}
	return err
}

func (w Runner) anyRouterStatus(ctx context.Context, j *claim, previous result, loc *time.Location) (result, int, error) {
	if err := w.beginAnyRouterStatus(context.WithoutCancel(ctx), j, previous); err != nil {
		return result{}, 0, err
	}
	s, f := j.anyRouterSession.Status(ctx, *j.site.AnyRouter, j.Day, loc)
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

func (w Runner) processAnyRouter(ctx context.Context, j claim, route outbound.Route) (Run, error) {
	cfg := j.site.AnyRouter
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	session, f := w.OpenAnyRouterSession(ctx, j.site, j.account, route)
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	defer session.Close(ctx)
	j.anyRouterSession = session
	before, f := session.Profile(ctx)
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
			return w.finish(ctx, j, done)
		}
	}

	var receipt anyrouter.Receipt
	paths := []string{anyrouter.CheckinPath}
	if j.account.AnyRouterAuth == anyrouter.CookieAuth {
		paths = []string{anyrouter.SignInPath, anyrouter.CheckinPath}
	}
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
	o := result{state: "verifying", http: httpCode, rewardValue: receipt.Reward, rewardSource: "receipt", accepted: receipt.Accepted}
	switch {
	case receipt.Duplicate:
		o.reason = "duplicate"
	case f != nil:
		o.reason, o.challenge = f.Code, f.Challenge
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	default:
		o.reason = "accepted"
	}
	if cfg.StatusPath == "" {
		switch {
		case receipt.Accepted:
			o.state, o.reason, o.day = "signed", "", j.Day
		case receipt.Duplicate:
			o.state, o.day = "already_signed", j.Day
		default:
			o.state, o.next = "unknown", nil
		}
	} else if f != nil && (f.NeedsAction() || f.Code == "forbidden") {
		o.state, o.next = "unknown", nil
	} else if o.next == nil {
		j.verify, j.version, j.accepted, j.duplicate, j.retries = true, &j.account.Version, receipt.Accepted, receipt.Duplicate, 0
		o, _, err = w.anyRouterStatus(ctx, &j, o, loc)
		if errors.Is(err, errLease) {
			return get(ctx, w.DB, j.ID)
		}
		if err != nil {
			return Run{}, err
		}
	}
	run, err := w.finish(context.WithoutCancel(ctx), j, o)
	if err == nil && receipt.Accepted && run.NewlySigned && run.RewardValue == nil && before.Quota != nil && before.Used != nil && *before.Used >= 0 {
		w.estimateReward(ctx, &run, j, route, before, loc)
	}
	return run, err
}

func (w Runner) estimateReward(ctx context.Context, run *Run, j claim, route outbound.Route, before anyrouter.Profile, loc *time.Location) {
	after, f := j.anyRouterSession.Profile(ctx)
	if f != nil || after.ID != before.ID || after.Quota == nil || after.Used == nil || *after.Used < *before.Used || w.Now().In(loc).Format(time.DateOnly) != j.Day {
		return
	}
	delta := new(big.Int).Sub(big.NewInt(*after.Quota), big.NewInt(*before.Quota))
	used := new(big.Int).Sub(big.NewInt(*after.Used), big.NewInt(*before.Used))
	delta.Add(delta, used)
	if delta.Sign() <= 0 {
		return
	}
	usd, _ := w.routerUSD(ctx, j.site.BaseURL, route, delta, "anyrouter_default")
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
