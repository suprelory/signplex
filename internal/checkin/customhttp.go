package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/customhttp"
	"signplex/internal/outbound"
	"signplex/internal/service"
)

func customPrepare(ctx context.Context, j claim, values map[string]string, r customhttp.Request) (*http.Request, *outbound.Failure) {
	req, err := j.site.CustomHTTP.Prepare(ctx, j.site.BaseURL, j.Day, values, r)
	if err != nil {
		return nil, &outbound.Failure{Code: "custom_request_invalid", Detail: err.Error()}
	}
	return req, nil
}

func (w Runner) customStatus(ctx context.Context, j claim, c *customhttp.Client, values map[string]string, loc *time.Location) (checkinrule.Status, *outbound.Failure) {
	cfg := j.site.CustomHTTP.Status
	req, f := customPrepare(ctx, j, values, cfg.Request)
	if f != nil {
		return checkinrule.Status{}, f
	}
	start := w.Now().In(loc).Format(time.DateOnly)
	r, f := c.Send(req, false)
	if f != nil {
		return checkinrule.Status{HTTP: r.HTTP}, f
	}
	state, f := cfg.Rule.Read(r, cfg.Success, cfg.DateField, cfg.RewardField, j.Day, start, w.Now().In(loc).Format(time.DateOnly))
	state.Reward = customhttp.SafeValue(state.Reward, values)
	return state, f
}
func customReward(format customhttp.AmountFormat, value *string) (*string, string) {
	if format.Unit == "raw" {
		return value, "custom_raw"
	}
	if value == nil {
		return nil, "custom_usd"
	}
	return format.USD(*value), "custom_usd"
}
func (w Runner) finishCustomHTTP(ctx context.Context, j claim, o result, c *customhttp.Client, values map[string]string) (Run, error) {
	run, err := w.finish(ctx, j, o)
	if !run.justSucceeded {
		return run, err
	}
	cfg := j.site.CustomHTTP.Balance
	if cfg == nil {
		return run, err
	}
	ctx, cancel := postCheckinContext(ctx)
	defer cancel()
	current, e := service.SiteByID(ctx, w.DB, j.SiteID)
	if e != nil || current.ConfigRevision != j.site.ConfigRevision {
		return run, err
	}
	// Do not use this execution's balance template after a configuration edit.
	currentRules, _ := json.Marshal(current.CustomHTTP)
	snapshotRules, _ := json.Marshal(j.site.CustomHTTP)
	if string(currentRules) != string(snapshotRules) {
		return run, err
	}
	req, f := customPrepare(ctx, j, values, cfg.Request)
	b := service.AccountBalance{RateSource: "custom"}
	if f == nil {
		r, failure := c.Send(req, false)
		f = failure
		if f == nil {
			if !checkinrule.Matches(r.Data, &cfg.Success) {
				f = &outbound.Failure{Code: "business_error", HTTP: r.HTTP}
			} else {
				value := customhttp.SafeValue(checkinrule.Reward(r.Data, cfg.Field), values)
				if value != nil {
					b.USD = cfg.USD(*value)
				}
				if b.USD == nil {
					f = &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
				}
			}
		}
	}
	w.saveBalance(ctx, j, b, f)
	return run, err
}

func (w Runner) processCustomHTTP(ctx context.Context, j claim) (Run, error) {
	cfg := j.site.CustomHTTP
	values, err := w.CustomCredentials(j.account)
	if err != nil {
		return w.finish(ctx, j, w.readFailure(j, &outbound.Failure{Code: "credential_unreadable"}))
	}
	if err := cfg.ValidateCredentials(values, false); err != nil {
		return w.finish(ctx, j, w.readFailure(j, &outbound.Failure{Code: "custom_request_invalid", Detail: err.Error()}))
	}
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	c := customhttp.New(j.route, w.UserAgent)
	var statusHTTP int
	if cfg.Status != nil {
		j.readEndpoint = cfg.Status.Request.Path
		state, f := w.customStatus(ctx, j, c, values, loc)
		if f != nil {
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
		}
		statusHTTP = state.HTTP
		if state.Signed {
			reward, source := customReward(cfg.Reward, state.Reward)
			return w.finish(ctx, j, result{state: "already_signed", day: state.Day, http: state.HTTP, rewardValue: reward, rewardSource: source})
		}
		if j.verify {
			return w.finish(ctx, j, w.readFailure(j, &outbound.Failure{Code: "no_record", HTTP: state.HTTP}))
		}
	} else if j.verify {
		return w.finish(ctx, j, w.customFailure(j, &outbound.Failure{Code: "receipt_only"}))
	}

	// Render before crossing the durable submit boundary. This also validates
	// account values without disclosing the resulting headers, query or body.
	req, f := customPrepare(ctx, j, values, cfg.Submit.Request)
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	if cfg.Turnstile != nil {
		token, f, err := w.solveTurnstile(ctx, &j, cfg.Turnstile.SiteKey)
		if err != nil {
			return Run{}, err
		}
		if f != nil {
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
		}
		if cfg.Status != nil {
			state, f := w.customStatus(ctx, j, c, values, loc)
			if f != nil {
				return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
			}
			statusHTTP = state.HTTP
			if state.Signed {
				reward, source := customReward(cfg.Reward, state.Reward)
				return w.finish(ctx, j, result{state: "already_signed", day: state.Day, http: state.HTTP, rewardValue: reward, rewardSource: source})
			}
		}
		switch cfg.Turnstile.TokenLocation {
		case "json":
			token.JSONField = cfg.Turnstile.TokenField
		case "form":
			token.FormField = cfg.Turnstile.TokenField
		default:
			token.QueryField = cfg.Turnstile.TokenField
		}
		req = req.WithContext(outbound.WithTurnstile(ctx, req.Method, req.URL.String(), token))
	}
	blocked, err := w.beginSubmitAt(ctx, &j, statusHTTP, cfg.Submit.Request.Path)
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, j.ID)
	}
	if err != nil {
		return Run{}, err
	}
	if blocked.state != "" {
		return w.finish(ctx, j, w.customFailure(j, &outbound.Failure{Code: blocked.reason}))
	}
	if w.Now().In(loc).Format(time.DateOnly) != j.Day {
		return w.finish(ctx, j, w.customFailure(j, &outbound.Failure{Code: "past_day"}))
	}
	r, f := c.Send(req, true)
	duplicate := (f == nil || r.HTTP == 409 && f.Code == "http_error") && checkinrule.Matches(r.Data, cfg.Submit.Duplicate)
	accepted := f == nil && checkinrule.Matches(r.Data, &cfg.Submit.Success)
	if accepted && duplicate {
		return w.finish(context.WithoutCancel(ctx), j, w.customFailure(j, &outbound.Failure{Code: "custom_response_conflict", HTTP: r.HTTP}))
	}
	if f != nil && !duplicate {
		return w.finish(context.WithoutCancel(ctx), j, w.customFailure(j, f))
	}
	if !accepted && !duplicate {
		return w.finish(context.WithoutCancel(ctx), j, w.customFailure(j, &outbound.Failure{Code: "business_error", HTTP: r.HTTP}))
	}
	dateOK := w.Now().In(loc).Format(time.DateOnly) == j.Day
	if cfg.Submit.DateField != "" {
		day, _ := checkinrule.Field(r.Data, cfg.Submit.DateField)
		dateOK = day == j.Day
	}
	if !dateOK {
		return w.finish(context.WithoutCancel(ctx), j, w.customFailure(j, &outbound.Failure{Code: "date_mismatch", HTTP: r.HTTP}))
	}
	value := outbound.TurnstileSafeValue(req.Context(), customhttp.SafeValue(checkinrule.Reward(r.Data, cfg.Submit.RewardField), values))
	reward, source := customReward(cfg.Reward, value)
	o := result{state: "signed", accepted: accepted, day: j.Day, http: r.HTTP, rewardValue: reward, rewardSource: source}
	if duplicate {
		o.state, o.reason = "already_signed", "duplicate"
	}
	return w.finishCustomHTTP(context.WithoutCancel(ctx), j, o, c, values)
}

func (w Runner) testCustomHTTP(ctx context.Context, s service.Site, a service.Account, route outbound.Route) (AccountTest, error) {
	query := s.CustomHTTP.Status != nil
	r := AccountTest{AccountID: a.ID, HasStatusQuery: &query}
	values, err := w.CustomCredentials(a)
	if err != nil {
		r.Status = "credential_unreadable"
		return r, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return r, err
	}
	j := claim{site: s, account: a, Run: Run{Day: w.Now().In(loc).Format(time.DateOnly)}}
	if _, f := customPrepare(ctx, j, values, s.CustomHTTP.Submit.Request); f != nil {
		r.Status, r.Detail = f.Code, f.Detail
		return r, nil
	}
	if !query {
		r.Status = "custom_config_valid"
		return r, nil
	}
	r.Endpoint = s.CustomHTTP.Status.Request.Path
	state, f := w.customStatus(ctx, j, customhttp.New(route, w.UserAgent), values, loc)
	r.HTTP, r.Field, r.Value, r.Day = state.HTTP, state.Field, state.Value, state.Day
	switch {
	case f != nil:
		r.Status, r.Detail, r.Challenge, r.network = f.Code, f.Detail, f.Challenge, f.Network
	case state.Signed:
		r.Status = "already_signed"
	default:
		r.Status = "ready"
	}
	return r, nil
}
