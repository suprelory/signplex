package checkin

import (
	"context"
	"errors"
	"time"

	"signplex/internal/outbound"
	"signplex/internal/runresult"
	"signplex/internal/service"
)

// Each submission crosses the persisted submit boundary once. All subsequent work is a status GET.
func (w Runner) processSub2API(ctx context.Context, j claim) (Run, error) {
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	rules := *j.site.Sub2API
	panel := w.Panel(j.site, j.account, j.route)
	status, f := panel.Status(ctx, rules, j.Day, loc)
	if f != nil {
		if !j.verify && f.Challenge == outbound.Turnstile && rules.Turnstile == nil && w.hasVerification(ctx) {
			f.Code = "turnstile_config_required"
		}
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	if status.Signed {
		state := "already_signed"
		if j.verify && j.version != nil && !j.duplicate {
			if j.accepted {
				state = "signed"
			} else {
				state = "confirmed"
			}
		}
		reward, source := runresult.Sub2APIReward(status.Reward)
		run, err := w.finish(ctx, j, result{state: state, day: status.Day, http: status.HTTP, rewardValue: reward, rewardSource: source})
		if run.justSucceeded {
			ctx, cancel := postCheckinContext(ctx)
			defer cancel()
			usd, failure := panel.Balance(ctx)
			w.saveBalance(ctx, j, service.AccountBalance{USD: &usd}, failure)
		}
		return run, err
	}
	if j.verify {
		return w.finish(ctx, j, w.readFailure(j, &outbound.Failure{Code: "no_record", HTTP: status.HTTP}))
	}
	submitCtx := ctx
	if rules.Turnstile != nil {
		token, failure, err := w.solveTurnstile(ctx, &j, rules.Turnstile.SiteKey)
		if err != nil {
			return Run{}, err
		}
		if failure != nil {
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, failure))
		}
		// Solving may outlive an access token or overlap a background refresh.
		// Re-read with the current session before using the single-use proof.
		status, f = panel.Status(ctx, rules, j.Day, loc)
		if f != nil {
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
		}
		if status.Signed {
			reward, source := runresult.Sub2APIReward(status.Reward)
			return w.finish(ctx, j, result{state: "already_signed", day: status.Day, http: status.HTTP, rewardValue: reward, rewardSource: source})
		}
		if rules.Turnstile.TokenLocation == "query" {
			token.QueryField = rules.Turnstile.TokenField
		} else {
			token.JSONField = rules.Turnstile.TokenField
		}
		submitCtx = outbound.WithTurnstile(ctx, "POST", j.site.BaseURL+rules.SubmitPath, token)
	}
	blocked, err := w.beginSubmit(ctx, &j, status.HTTP)
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, j.ID)
	}
	if err != nil {
		return Run{}, err
	}
	if blocked.state != "" {
		return w.finish(ctx, j, blocked)
	}
	receipt, f, httpCode := panel.Submit(submitCtx, rules)
	if f != nil && f.Challenge == outbound.Turnstile && rules.Turnstile == nil && w.hasVerification(ctx) {
		f.Code = "turnstile_config_required"
	}
	if f != nil && f.Code == "settings_unavailable" && httpCode == 0 {
		// The local User-Agent lookup failed before the request reached the network.
		o := w.readFailure(j, f)
		o.clearSubmit = true
		return w.finish(ctx, j, o)
	}
	reward, source := runresult.Sub2APIReward(receipt.Reward)
	o := result{state: "verifying", http: httpCode, rewardValue: reward, rewardSource: source, accepted: receipt.Accepted}
	switch {
	case receipt.Duplicate:
		o.reason = "duplicate"
	case f != nil:
		o.reason, o.challenge, o.network = f.Code, f.Challenge, f.Network
		if f.Challenge == outbound.Turnstile {
			o.state = "unknown"
		}
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	case !receipt.Accepted:
		o.reason = "submit_unconfirmed"
	}
	run, err := w.finish(ctx, j, o)
	if err != nil || run.State != "verifying" || o.next != nil {
		return run, err
	}
	return w.process(ctx, j.ID, "auto", nil, &j)
}
