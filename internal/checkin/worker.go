package checkin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/service"
	"signplex/internal/sub2api"
)

type probeCache struct {
	loaded   bool
	routeKey string
	flags    newapi.Flags
	failure  *newapi.Failure
}

func (c *probeCache) read(ctx context.Context, client *newapi.Client, url, routeKey string) (newapi.Flags, *newapi.Failure) {
	if !c.loaded || c.routeKey != routeKey {
		c.flags, c.failure = client.Capabilities(ctx, url)
		c.loaded = true
		c.routeKey = routeKey
	}
	return c.flags, c.failure
}

type claim struct {
	Run
	site             service.Site
	account          service.Account
	lease            string
	attempt          int64
	restore          string
	verify           bool
	started          time.Time
	anyRouterSession *service.AnyRouterSession
	agent            *service.AgentSession
	loginSnapshot    service.LoginSnapshot
	loginStarted     int64
	readEndpoint     string
	readCode         string
}

func (w Runner) claim(ctx context.Context, id int64, mode string) (j claim, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		var x error
		j.Run, x = get(ctx, tx, id)
		if x != nil {
			return x
		}
		now := w.Now()
		if j.Complete() || j.leaseUntil != nil && *j.leaseUntil > now.Unix() || j.NextTry != nil && *j.NextTry > now.Unix() {
			return nil
		}
		switch j.State {
		case "unknown", "expired", "failed", "needs_action":
			if mode == "auto" {
				return nil
			}
		}
		j.account, x = service.AccountByID(ctx, tx, j.AccountID)
		if x != nil {
			return x
		}
		j.site, x = service.SiteByID(ctx, tx, j.SiteID)
		if x != nil {
			return x
		}
		loc, x := time.LoadLocation(j.Timezone)
		if x != nil {
			return x
		}
		past := now.In(loc).Format(time.DateOnly) != j.Day
		j.verify = mode == "verify" || j.State == "submitting" || j.State == "verifying" || j.State == "unknown" || j.State == "expired" || j.version != nil
		if (j.site.Kind == sub2api.Kind || j.site.Kind == anyrouter.Kind) && j.version != nil {
			var snapshot []byte
			if x = tx.QueryRowContext(ctx, "SELECT verify_config FROM runs WHERE id=?", id).Scan(&snapshot); x != nil {
				return x
			}
			var config any = &j.site.Sub2API
			if j.site.Kind == anyrouter.Kind {
				config = &j.site.AnyRouter
			}
			// Decode into a fresh object so fields omitted by the snapshot stay absent.
			j.site.Sub2API, j.site.AnyRouter = nil, nil
			if x = json.Unmarshal(snapshot, config); x != nil {
				return x
			}
		}
		if j.site.Kind == agentrouter.Kind && j.version != nil {
			var raw []byte
			x = tx.QueryRowContext(ctx, `SELECT verify_config,COALESCE((SELECT MAX(started_at) FROM attempts WHERE run_id=runs.id AND step='submit' AND endpoint=?),0) FROM runs WHERE id=?`, agentrouter.LoginPath, id).Scan(&raw, &j.loginStarted)
			if x != nil {
				return x
			}
			if x = json.Unmarshal(raw, &j.loginSnapshot); x != nil {
				return x
			}
		}
		if _, x = tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,result_code='interrupted' WHERE run_id=? AND finished_at IS NULL", now.Unix(), id); x != nil {
			return x
		}
		if !j.account.Enabled || !j.site.Enabled || past && !j.verify {
			state, reason := "needs_action", "paused"
			if j.verify {
				state = "unknown"
			} else if past {
				state, reason = "expired", "past_day"
			}
			_, x = tx.ExecContext(ctx, "UPDATE runs SET state=?,reason=?,lease_id=NULL,lease_until=NULL,next_try_at=NULL,updated_at=? WHERE id=?", state, reason, now.Unix(), id)
			j.State, j.Reason, j.NextTry = state, reason, nil
			return x
		}
		if j.verify && j.version != nil && *j.version != j.account.Version && mode != "verify" {
			j.State, j.Reason, j.NextTry = "unknown", "credential_changed", nil
			_, x = tx.ExecContext(ctx, "UPDATE runs SET state='unknown',reason='credential_changed',lease_id=NULL,lease_until=NULL,next_try_at=NULL,updated_at=? WHERE id=?", now.Unix(), id)
			return x
		}
		if j.State == "failed" || j.State == "needs_action" || j.State == "unknown" {
			j.retries = 0
		}
		if mode == "verify" && j.version == nil && j.State != "unknown" && j.State != "verifying" && j.State != "submitting" {
			j.restore = j.State
			if j.restore == "checking" {
				j.restore = "pending"
			}
		}
		j.lease = secret.ID()
		state, step := "checking", "status"
		if j.verify {
			state, step = "verifying", "verify"
			// A read-only inspection of a safe task should not turn it into
			// an uncertain submission if the inspecting process is interrupted.
			if j.restore != "" {
				state = j.restore
			}
		}
		res, x := tx.ExecContext(ctx, "UPDATE runs SET state=?,lease_id=?,lease_until=?,next_try_at=NULL,updated_at=?,retry_count=? WHERE id=? AND state=? AND COALESCE(lease_until,0)<=?", state, j.lease, now.Add(90*time.Second).Unix(), now.Unix(), j.retries, id, j.State, now.Unix())
		if x != nil {
			return x
		}
		n, x := res.RowsAffected()
		if x != nil {
			return x
		}
		if n != 1 {
			j.lease = ""
			return nil
		}
		j.State = state
		j.started = now
		endpoint := ""
		if j.site.Kind == anyrouter.Kind && !(j.verify && j.site.AnyRouter.StatusPath == "") {
			endpoint = anyrouter.ProfilePath
		}
		res, x = tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES (?,?,?,?,NULLIF(?,''))", id, step, j.account.Version, now.Unix(), endpoint)
		if x != nil {
			return x
		}
		j.attempt, x = res.LastInsertId()
		return x
	})
	return
}

type result struct {
	day           string
	challenge     string
	accepted      bool
	rewardValue   *string
	rewardSource  string
	state, reason string
	http          int
	record        *newapi.Record
	next          *int64
	tries         int
	clearSubmit   bool
	transaction   func(*sql.Tx) error
}

var errLease = errors.New("任务租约已转移")

func requireChange(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errLease
	}
	return nil
}
func (w Runner) finish(ctx context.Context, j claim, o result) (Run, error) {
	err := w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now().Unix()
		var day any
		var reward *int64
		if o.record != nil {
			day = o.record.Day
			reward = o.record.Reward
		}
		if o.day != "" {
			day = o.day
		}
		x := requireChange(tx.ExecContext(ctx, `UPDATE runs SET state=?,reason=NULLIF(?,''),remote_day=COALESCE(?,remote_day),reward_quota=CASE WHEN ? THEN ? ELSE reward_quota END,next_try_at=?,retry_count=?,updated_at=?,lease_id=NULL,lease_until=NULL,
submit_version=CASE WHEN ? THEN NULL ELSE submit_version END,duplicate_reply=CASE WHEN ?='duplicate' THEN 1 ELSE duplicate_reply END,
submit_ack=MAX(submit_ack,?),reward_source=CASE WHEN reward_value IS NULL AND ? IS NOT NULL THEN NULLIF(?,'') ELSE reward_source END,
reward_value=COALESCE(reward_value,?) WHERE id=? AND lease_id=? AND lease_until>?`,
			o.state, o.reason, day, o.record != nil, reward, o.next, o.tries, now, o.clearSubmit, o.reason, o.accepted, o.rewardValue, o.rewardSource, o.rewardValue, j.ID, j.lease, now))
		if x != nil {
			return x
		}
		if o.transaction != nil {
			if err := o.transaction(tx); err != nil {
				return err
			}
		}
		code := o.reason
		if code == "" {
			code = o.state
		}
		return requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=?,challenge=NULLIF(?,'') WHERE id=? AND finished_at IS NULL", now, o.http, code, o.challenge, j.attempt))
	})
	if err != nil && !errors.Is(err, errLease) {
		return Run{}, err
	}
	r, x := get(ctx, w.DB, j.ID)
	r.NewlySigned = err == nil && o.state == "signed"
	if err == nil && x == nil && w.Logger != nil {
		w.Logger.InfoContext(ctx, "check-in step finished", "site_id", j.SiteID, "account_id", j.AccountID, "run_id", j.ID, "step", j.State, "state", r.State, "reason", r.Reason, "elapsed_ms", w.Now().Sub(j.started).Milliseconds())
	}
	return r, x
}

func (w Runner) readFailure(j claim, f *newapi.Failure) result {
	o := result{state: "failed", reason: f.Code, http: f.HTTP, challenge: f.Challenge, tries: j.retries + 1}
	if j.verify {
		o.state = "unknown"
	} else if f.NeedsAction() {
		o.state = "needs_action"
	}
	if f.RetryAfter > 0 {
		at := w.Now().Add(f.RetryAfter).Unix()
		o.next = &at
	}
	if j.restore != "" {
		o.state = j.restore
		return o
	}
	if (f.Temporary() || f.Code == "no_record") && o.tries < 3 {
		o.state = "pending"
		if j.verify {
			o.state = "verifying"
		}
		delay := time.Minute
		if o.tries > 1 {
			delay = 5 * time.Minute
		}
		at := w.Now().Add(max(delay, f.RetryAfter)).Unix()
		o.next = &at
	}
	return o
}

// The commit of this transaction is the boundary after which recovery only reads the remote record.
func (w Runner) beginSubmit(ctx context.Context, j *claim, statusHTTP int) (blocked result, err error) {
	return w.beginSubmitAt(ctx, j, statusHTTP, "")
}

func (w Runner) beginSubmitAt(ctx context.Context, j *claim, statusHTTP int, endpoint string) (blocked result, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now()
		a, x := service.AccountByID(ctx, tx, j.AccountID)
		if x != nil {
			return x
		}
		s, x := service.SiteByID(ctx, tx, j.SiteID)
		if x != nil {
			return x
		}
		loc, x := time.LoadLocation(s.Timezone)
		if x != nil {
			return x
		}
		if !s.Enabled || !a.Enabled {
			blocked = result{state: "needs_action", reason: "paused"}
			return nil
		}
		if a.Version != j.account.Version {
			blocked = result{state: "needs_action", reason: "credential_changed"}
			return nil
		}
		snapshot, x := time.LoadLocation(j.Timezone)
		if x != nil {
			return x
		}
		if now.In(loc).Format(time.DateOnly) != j.Day || now.In(snapshot).Format(time.DateOnly) != j.Day {
			blocked = result{state: "expired", reason: "past_day"}
			return nil
		}
		var verifyConfig *string
		if s.Kind == sub2api.Kind || s.Kind == anyrouter.Kind {
			if a.NeedsCredentials {
				reason := a.RefreshResult
				if s.Kind == anyrouter.Kind {
					reason = a.CookieStatus
				}
				blocked = result{state: "needs_action", reason: reason}
				return nil
			}
			if s.ConfigRevision != j.site.ConfigRevision {
				blocked = result{state: "pending", reason: "config_changed"}
				return nil
			}
			var cfg any = j.site.Sub2API
			if s.Kind == anyrouter.Kind {
				cfg = j.site.AnyRouter
				if err := j.anyRouterSession.Fence(ctx, tx); err != nil {
					var failure *outbound.Failure
					if !errors.As(err, &failure) {
						return err
					}
					blocked = result{state: "needs_action", reason: failure.Code}
					return nil
				}
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				return err
			}
			value := string(raw)
			verifyConfig = &value
		}
		if s.Kind == agentrouter.Kind {
			if a.NeedsCredentials {
				blocked = result{state: "needs_action", reason: a.SessionStatus}
				return nil
			}
			if err := j.agent.Fence(ctx, tx); err != nil {
				if f, ok := errors.AsType[*outbound.Failure](err); ok {
					blocked = result{state: "needs_action", reason: f.Code}
					return nil
				}
				return err
			}
			j.loginSnapshot = j.agent.Snapshot()
			raw, err := json.Marshal(j.loginSnapshot)
			if err != nil {
				return err
			}
			value := string(raw)
			verifyConfig = &value
		}
		previousState, code := "checking", "ready"
		if s.Kind == agentrouter.Kind {
			code = j.readCode
			if code == "" {
				code = "login_ready"
			}
		}
		var previousVersion *int
		var previousEndpoint *string
		if s.Kind == anyrouter.Kind && a.AnyRouterAuth == anyrouter.CookieAuth && endpoint == anyrouter.CheckinPath {
			path := anyrouter.SignInPath
			previousState, code, previousVersion, previousEndpoint = "submitting", "endpoint_missing", &a.Version, &path
		}
		x = requireChange(tx.ExecContext(ctx, `UPDATE runs SET state='submitting',submit_version=?,verify_config=?,retry_count=0,lease_until=?,updated_at=?
 WHERE id=? AND state=? AND submit_version IS ? AND lease_id=? AND lease_until>?`, a.Version, verifyConfig, now.Add(90*time.Second).Unix(), now.Unix(), j.ID, previousState, previousVersion, j.lease, now.Unix()))
		if x != nil {
			return x
		}
		if x = requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=? WHERE id=? AND finished_at IS NULL AND (? IS NULL OR endpoint=?)", now.Unix(), statusHTTP, code, j.attempt, previousEndpoint, previousEndpoint)); x != nil {
			return x
		}
		res, x := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES (?,'submit',?,?,NULLIF(?,''))", j.ID, a.Version, now.Unix(), endpoint)
		if x != nil {
			return x
		}
		j.attempt, x = res.LastInsertId()
		j.State, j.started = "submitting", now
		return x
	})
	return
}

func (w Runner) process(ctx context.Context, id int64, mode string, cache *probeCache, route *outbound.Route) (Run, error) {
	j, err := w.claim(ctx, id, mode)
	if err != nil || j.lease == "" {
		return j.Run, err
	}
	if j.verify && j.ReceiptOnly {
		state := j.restore
		if state == "" {
			state = "unknown"
		}
		return w.finish(ctx, j, result{state: state, reason: "receipt_only"})
	}
	if route == nil {
		selected, err := w.ProxyRoute(ctx, j.account.EffectiveProxyID(j.site))
		if err != nil {
			return w.finish(ctx, j, w.readFailure(j, &newapi.Failure{Code: "proxy_unavailable"}))
		}
		defer selected.Close()
		route = &selected
	}
	if j.site.Kind == agentrouter.Kind {
		return w.processAgent(ctx, j, *route)
	}
	if j.site.Kind == sub2api.Kind {
		return w.processSub2API(ctx, j, *route)
	}
	if j.site.Kind == anyrouter.Kind {
		return w.processAnyRouter(ctx, j, *route)
	}
	credentials, err := w.Credential(j.account)
	if err != nil {
		state := "needs_action"
		if j.verify {
			state = "unknown"
		}
		return w.finish(ctx, j, result{state: state, reason: "credential_unreadable"})
	}
	client := w.Client.Via(*route)
	var flags newapi.Flags
	if !j.verify {
		var f *newapi.Failure
		flags, f = cache.read(ctx, client, j.site.BaseURL, route.Key)
		if f != nil {
			return w.finish(ctx, j, w.readFailure(j, f))
		}
		if !flags.Enabled {
			return w.finish(ctx, j, result{state: "needs_action", reason: "feature_disabled"})
		}
	}
	status, f := client.Status(ctx, j.site.BaseURL, credentials, j.Day)
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	if status.Match != nil {
		state := "already_signed"
		if j.verify && j.version != nil && !j.duplicate {
			state = "confirmed"
		}
		// Immediate reconciliation shares the original probe. A standalone verification
		// only needs the public rate once it has found a nonzero reward.
		rate := cache.flags.QuotaRate
		if (!cache.loaded || cache.routeKey != route.Key) && status.Match.Reward != nil && *status.Match.Reward != 0 {
			rate = client.QuotaRate(ctx, j.site.BaseURL)
		}
		return w.finishQuota(ctx, j, state, status.HTTP, status.Match, rate)
	}
	if j.verify {
		return w.finish(ctx, j, w.readFailure(j, &newapi.Failure{Code: "no_record", HTTP: status.HTTP}))
	}
	if status.Today {
		return w.finish(ctx, j, result{state: "verifying", reason: "date_mismatch", http: status.HTTP})
	}
	if flags.Turnstile {
		return w.finish(ctx, j, result{state: "needs_action", reason: "interaction_required", http: status.HTTP})
	}
	blocked, err := w.beginSubmit(ctx, &j, status.HTTP)
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, id)
	}
	if err != nil {
		return Run{}, err
	}
	if blocked.state != "" {
		return w.finish(ctx, j, blocked)
	}
	record, code, f := client.Submit(ctx, j.site.BaseURL, credentials)
	if f != nil && f.Code == "settings_unavailable" {
		// The local settings read failed before the POST reached the transport.
		o := w.readFailure(j, f)
		o.clearSubmit = true
		return w.finish(ctx, j, o)
	}
	o := result{state: "verifying", http: code}
	if f != nil {
		o.reason = f.Code
		if f.NeedsAction() {
			o.state = "needs_action"
			o.clearSubmit = true
		}
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	} else if record.Day != j.Day {
		o.reason, o.record = "date_mismatch", &record
	} else {
		return w.finishQuota(ctx, j, "signed", code, &record, flags.QuotaRate)
	}
	r, err := w.finish(ctx, j, o)
	if err != nil || o.state != "verifying" || r.State != "verifying" {
		return r, err
	}
	return w.process(ctx, id, "auto", cache, route)
}

func (w Runner) finishQuota(ctx context.Context, j claim, state string, httpCode int, record *newapi.Record, rate newapi.QuotaRate) (Run, error) {
	r, err := w.finish(ctx, j, result{state: state, http: httpCode, record: record,
		rewardValue: rate.RewardUSD(record.Reward), rewardSource: quotaUSD})
	r.rewardChecked = true
	return r, err
}

type AccountTest struct {
	Endpoint       string          `json:"endpoint,omitempty"`
	Challenge      string          `json:"challenge,omitempty"`
	SessionValid   bool            `json:"session_valid,omitempty"`
	VerifiedUserID int64           `json:"verified_user_id,string,omitempty"`
	HasStatusQuery *bool           `json:"has_status_query,omitempty"`
	HTTP           int             `json:"http_status,omitempty"`
	Field          string          `json:"field,omitempty"`
	Value          json.RawMessage `json:"value,omitempty"`
	Day            string          `json:"day,omitempty"`
	AccountID      string          `json:"account_id"`
	Status         string          `json:"status"`
}

func (w Runner) TestAccount(ctx context.Context, id string) (AccountTest, error) {
	r := AccountTest{AccountID: id}
	a, err := service.AccountByID(ctx, w.DB, id)
	if err != nil {
		return r, err
	}
	s, err := service.SiteByID(ctx, w.DB, a.SiteID)
	if err != nil {
		return r, err
	}
	route, err := w.ProxyRoute(ctx, a.EffectiveProxyID(s))
	if err != nil {
		r.Status = "proxy_unavailable"
		return r, nil
	}
	defer route.Close()
	if s.Kind == agentrouter.Kind {
		return w.testAgent(ctx, s, a, route)
	}
	if s.Kind == anyrouter.Kind {
		return w.testAnyRouter(ctx, s, a, route)
	}
	if s.Kind == sub2api.Kind {
		loc, err := time.LoadLocation(s.Timezone)
		if err != nil {
			return r, err
		}
		state, f := w.Panel(s, a, route).Status(ctx, *s.Sub2API, w.Now().In(loc).Format(time.DateOnly), loc)
		r.HTTP, r.Field, r.Value, r.Day = state.HTTP, state.Field, state.Value, state.Day
		switch {
		case f != nil:
			r.Status = f.Code
		case state.Signed:
			r.Status = "already_signed"
		default:
			r.Status = "ready"
		}
		return r, nil
	}
	credentials, err := w.Credential(a)
	if err != nil {
		return r, err
	}
	client := w.Client.Via(route)
	flags, f := client.Capabilities(ctx, s.BaseURL)
	if f != nil {
		r.Status = f.Code
		return r, nil
	}
	if !flags.Enabled {
		r.Status = "feature_disabled"
		return r, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return r, err
	}
	state, f := client.Status(ctx, s.BaseURL, credentials, w.Now().In(loc).Format(time.DateOnly))
	switch {
	case f != nil:
		r.Status = f.Code
	case state.Match != nil:
		r.Status = "already_signed"
	case state.Today:
		r.Status = "date_mismatch"
	case flags.Turnstile:
		r.Status = "interaction_required"
	default:
		r.Status = "ready"
	}
	return r, nil
}
