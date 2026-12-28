package checkin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/customhttp"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/service"
	"signplex/internal/sub2api"
)

type probeCache struct {
	baseURL  string
	routeKey string
	flags    newapi.Flags
	failure  *newapi.Failure
}

const missingTodayRecord = "原站显示今日已签，但月度记录缺少目标日。请核对站点时区与原站换日时间。"
const missingTodayFlag = "月度记录已有目标日签到，但原站显示今日未签。请核对站点时区与原站换日时间。"

func (c *probeCache) read(ctx context.Context, client *newapi.Client, url, routeKey string) (newapi.Flags, *newapi.Failure) {
	if c.baseURL != url || c.routeKey != routeKey {
		c.flags, c.failure = client.Capabilities(ctx, url)
		c.baseURL, c.routeKey = url, routeKey
	}
	return c.flags, c.failure
}

type claim struct {
	Run
	priorState       string
	priorReason      string
	route            outbound.Route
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
	triggerMode      string
}

func (w Runner) claim(ctx context.Context, id int64, mode string) (j claim, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		var x error
		j.Run, x = get(ctx, tx, id)
		if x != nil {
			return x
		}
		now := w.Now()
		j.priorState, j.priorReason, j.started = j.State, j.Reason, now
		if j.Complete() || j.leaseUntil != nil && *j.leaseUntil > now.Unix() {
			return nil
		}
		if j.SiteKind == customhttp.Kind {
			return w.claimCustomHTTP(ctx, tx, &j, mode)
		}
		// A submitted run can recheck an unsigned status during the local retry delay.
		manualRecheck := mode != "auto" && (j.SiteKind == "new-api" || j.SiteKind == anyrouter.Kind) && j.SubmitAttempted && j.Reason == "no_record"
		if mode != "auto" && j.NewAPIDay != nil && j.NewAPIDay.Waiting && (j.Reason == "date_mismatch" || j.Reason == "no_record") {
			manualRecheck = true
		}
		if !manualRecheck && j.NextTry != nil && *j.NextTry > now.Unix() {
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
		if j.SiteKind == "new-api" {
			j.prepareNewAPI(mode, past)
		}
		if j.site.Kind == sub2api.Kind && j.version != nil {
			var snapshot []byte
			if x = tx.QueryRowContext(ctx, "SELECT verify_config FROM runs WHERE id=?", id).Scan(&snapshot); x != nil {
				return x
			}
			var config any = &j.site.Sub2API
			// Decode into a fresh object so fields omitted by the snapshot stay absent.
			j.site.Sub2API = nil
			j.site.CustomHTTP = nil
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
		if _, x = tx.ExecContext(ctx, "UPDATE verification_tasks SET finished_at=?,result_code='interrupted' WHERE run_id=? AND finished_at IS NULL", now.Unix(), id); x != nil {
			return x
		}
		if mode == "auto" && !j.verify && j.State == "checking" {
			var hadTask bool
			if x = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM verification_tasks WHERE run_id=?)", id).Scan(&hadTask); x != nil {
				return x
			}
			if hadTask {
				j.State, j.Reason, j.NextTry = "needs_action", "verification_interrupted", nil
				_, x = tx.ExecContext(ctx, "UPDATE runs SET state='needs_action',reason='verification_interrupted',lease_id=NULL,lease_until=NULL,next_try_at=NULL,updated_at=? WHERE id=?", now.Unix(), id)
				return x
			}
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
		endpoint := ""
		if j.site.Kind == anyrouter.Kind {
			endpoint = anyrouter.ProfilePath
		}
		if j.site.Kind == customhttp.Kind && j.site.CustomHTTP.Status != nil {
			endpoint = j.site.CustomHTTP.Status.Request.Path
		}
		res, x = tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES (?,?,?,?,NULLIF(?,''))", id, step, j.account.Version, now.Unix(), endpoint)
		if x != nil {
			return x
		}
		j.attempt, x = res.LastInsertId()
		return x
	})
	if err == nil && j.lease == "" && (j.State != j.priorState || j.Reason != j.priorReason) {
		w.logStep(ctx, j, "recovery", result{state: j.State, reason: j.Reason, tries: j.retries})
		w.NotificationWake.Notify()
	}
	return
}

type result struct {
	day           string
	network       outbound.NetworkError
	challenge     string
	accepted      bool
	receiptQuota  *int64
	detail        string
	rewardValue   *string
	rewardSource  string
	state, reason string
	http          int
	record        *newapi.Record
	next          *int64
	tries         int
	clearSubmit   bool
	attemptReason string
	notBefore     *int64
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
	success := o.state == "signed" || o.state == "confirmed"
	if success {
		ctx = context.WithoutCancel(ctx)
	}
	err := w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now().Unix()
		if j.SiteKind == customhttp.Kind && (o.state == "signed" || o.state == "already_signed") {
			a, err := service.AccountByID(ctx, tx, j.AccountID)
			if err != nil {
				return err
			}
			if a.Version != j.account.Version {
				o = w.customFailure(j, &outbound.Failure{Code: "credential_changed", HTTP: o.http})
			}
		}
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
submit_ack=MAX(submit_ack,?),receipt_quota=COALESCE(?,receipt_quota),reward_source=CASE WHEN reward_value IS NULL THEN COALESCE(NULLIF(?,''),reward_source) ELSE reward_source END,
reward_value=COALESCE(reward_value,?) WHERE id=? AND lease_id=? AND lease_until>?`,
			o.state, o.reason, day, o.record != nil, reward, o.next, o.tries, now, o.clearSubmit, o.reason, o.accepted, o.receiptQuota, o.rewardSource, o.rewardValue, j.ID, j.lease, now))
		if x != nil {
			return x
		}
		if j.NewAPIDay != nil {
			if o.state == "expired" || success || o.state == "already_signed" {
				j.NewAPIDay.Waiting = false
			}
			raw, err := json.Marshal(j.NewAPIDay)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE runs SET verify_config=? WHERE id=?", string(raw), j.ID); err != nil {
				return err
			}
		}
		if j.SiteKind == customhttp.Kind {
			if _, x = tx.ExecContext(ctx, "UPDATE runs SET retry_not_before=? WHERE id=?", o.notBefore, j.ID); x != nil {
				return x
			}
			if o.state == "signed" || o.state == "already_signed" {
				if _, x = tx.ExecContext(ctx, "UPDATE runs SET reward_value=?,reward_source=? WHERE id=?", o.rewardValue, o.rewardSource, j.ID); x != nil {
					return x
				}
			}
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
		if o.attemptReason != "" {
			code = o.attemptReason
		}
		return requireChange(tx.ExecContext(ctx, `UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=?,challenge=NULLIF(?,''),
endpoint=COALESCE(NULLIF(?,''),endpoint),response_detail=NULLIF(?,''),network_cause=NULLIF(?,'') WHERE id=? AND finished_at IS NULL`, now, o.http, code, o.challenge, j.readEndpoint, o.detail, o.network.Cause, j.attempt))
	})
	if err != nil && !errors.Is(err, errLease) {
		return Run{}, err
	}
	r, x := get(ctx, w.Reader(), j.ID)
	r.NewlySigned = err == nil && o.state == "signed"
	// Keep the receipt, but skip follow-up requests if the site moved during submission.
	r.justSucceeded = (o.state == "signed" || o.state == "confirmed") && err == nil && x == nil && r.State == o.state &&
		r.version != nil && *r.version == j.account.Version && r.rewardLocation.baseURL == j.site.BaseURL
	if err == nil {
		logged := o
		if logged.attemptReason != "" {
			logged.reason = logged.attemptReason
		}
		w.logStep(ctx, j, j.operation(), logged)
		w.NotificationWake.Notify()
	}
	return r, x
}

func (w Runner) readFailure(j claim, f *newapi.Failure) result {
	if j.SiteKind == customhttp.Kind {
		return w.customFailure(j, f)
	}
	o := result{state: "failed", reason: f.Code, http: f.HTTP, challenge: f.Challenge, detail: f.Detail, network: f.Network, tries: j.retries + 1}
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
	if j.SiteKind == "new-api" && j.NewAPIDay != nil && j.NewAPIDay.Waiting && f.RetryAfter > 0 {
		o.state = "verifying"
		at := w.Now().Add(max(time.Minute, f.RetryAfter)).Unix()
		o.next = &at
		return o
	}
	if j.verify && f.Code == "no_record" && j.NextTry != nil && *j.NextTry > j.started.Unix() {
		// An early manual read that still finds no record keeps the scheduled retry.
		o.state, o.next, o.tries = "verifying", j.NextTry, j.retries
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

// Register each submission before network I/O. Most adapters then recover by
// querying. Custom sites can start a new execution after recording failure.
func (w Runner) beginSubmit(ctx context.Context, j *claim, statusHTTP int) (blocked result, err error) {
	return w.beginSubmitAt(ctx, j, statusHTTP, "")
}

func (w Runner) beginSubmitAt(ctx context.Context, j *claim, statusHTTP int, endpoint string) (blocked result, err error) {
	var started time.Time
	var previous result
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
		if s.BaseURL != j.site.BaseURL {
			blocked = result{state: "needs_action", reason: "config_changed"}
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
		var previousVersion *int
		if s.Kind == "new-api" && j.NewAPIDay != nil {
			if j.version != nil {
				if !j.canResumeNewAPI() || j.NewAPIDay.FirstUnsignedAt == 0 || *j.version != a.Version {
					return errLease
				}
				previousVersion = j.version
			}
			j.NewAPIDay.Waiting = false
			raw, err := json.Marshal(j.NewAPIDay)
			if err != nil {
				return err
			}
			verifyConfig = new(string(raw))
		}
		if s.Kind == customhttp.Kind {
			if s.ConfigRevision != j.site.ConfigRevision {
				blocked = result{state: "needs_action", reason: "config_changed"}
				return nil
			}
			raw, err := json.Marshal(j.site.CustomHTTP)
			if err != nil {
				return err
			}
			verifyConfig = new(string(raw))
		}
		if s.Kind == sub2api.Kind {
			if a.NeedsCredentials {
				blocked = result{state: "needs_action", reason: a.RefreshResult}
				return nil
			}
			if s.ConfigRevision != j.site.ConfigRevision {
				blocked = result{state: "pending", reason: "config_changed"}
				return nil
			}
			raw, err := json.Marshal(j.site.Sub2API)
			if err != nil {
				return err
			}
			verifyConfig = new(string(raw))
		}
		if s.Kind == anyrouter.Kind {
			if a.NeedsCredentials {
				blocked = result{state: "needs_action", reason: a.SessionStatus}
				return nil
			}
			if err := j.anyRouterSession.Fence(ctx, tx); err != nil {
				var failure *outbound.Failure
				if !errors.As(err, &failure) {
					return err
				}
				blocked = result{state: "needs_action", reason: failure.Code}
				return nil
			}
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
			code = "login_ready"
		}
		tries := 0
		if s.Kind == customhttp.Kind {
			tries = j.retries
		}
		x = requireChange(tx.ExecContext(ctx, `UPDATE runs SET state='submitting',submit_version=?,verify_config=?,retry_count=?,lease_until=?,updated_at=?
 WHERE id=? AND state=? AND submit_version IS ? AND lease_id=? AND lease_until>?`, a.Version, verifyConfig, tries, now.Add(90*time.Second).Unix(), now.Unix(), j.ID, previousState, previousVersion, j.lease, now.Unix()))
		if x != nil {
			return x
		}
		if x = requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,http_status=NULLIF(?,0),result_code=?,endpoint=COALESCE(NULLIF(?,''),endpoint) WHERE id=? AND finished_at IS NULL", now.Unix(), statusHTTP, code, j.readEndpoint, j.attempt)); x != nil {
			return x
		}
		method := "POST"
		if s.Kind == customhttp.Kind {
			method = s.CustomHTTP.Submit.Request.Method
		}
		res, x := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint,method) VALUES (?,'submit',?,?,NULLIF(?,''),?)", j.ID, a.Version, now.Unix(), endpoint, method)
		if x != nil {
			return x
		}
		j.attempt, x = res.LastInsertId()
		if x == nil && s.Kind == customhttp.Kind {
			_, x = tx.ExecContext(ctx, "UPDATE attempts SET execution_no=?,trigger_mode=?,config_revision=?,request_config=? WHERE id=?", j.ExecutionCount, j.triggerMode, s.ConfigRevision, verifyConfig, j.attempt)
		}
		started, previous = now, result{state: "submitting", reason: code, http: statusHTTP}
		return x
	})
	if err == nil && !started.IsZero() {
		w.logStep(ctx, *j, j.operation(), previous)
		j.State, j.started, j.readEndpoint = "submitting", started, ""
	}
	return
}

func (w Runner) process(ctx context.Context, id int64, mode string, cache *probeCache, previous *claim) (Run, error) {
	j, err := w.claim(ctx, id, mode)
	if err != nil || j.lease == "" {
		return j.Run, err
	}
	if j.verify && j.ReceiptOnly {
		if j.SiteKind == customhttp.Kind {
			return w.finish(ctx, j, w.customFailure(j, &outbound.Failure{Code: "receipt_only"}))
		}
		state := j.restore
		if state == "" {
			state = "unknown"
		}
		return w.finish(ctx, j, result{state: state, reason: "receipt_only"})
	}
	if previous == nil {
		j.route, err = w.ProxyRoute(ctx, j.account.EffectiveProxyID(j.site))
		if err != nil {
			return w.finish(ctx, j, w.readFailure(j, &newapi.Failure{Code: "proxy_unavailable"}))
		}
		defer j.route.Close()
	} else {
		// Immediate verification uses the submission's route, including its write fence.
		j.route = previous.route
		j.account.BalanceRevision = previous.account.BalanceRevision
	}
	if j.site.Kind == agentrouter.Kind {
		return w.processAgent(ctx, j)
	}
	if j.site.Kind == sub2api.Kind {
		return w.processSub2API(ctx, j)
	}
	if j.site.Kind == anyrouter.Kind {
		return w.processAnyRouter(ctx, j)
	}
	if j.site.Kind == customhttp.Kind {
		return w.processCustomHTTP(ctx, j)
	}
	credentials, err := w.Credential(j.account)
	if err != nil {
		state := "needs_action"
		if j.verify {
			state = "unknown"
		}
		return w.finish(ctx, j, result{state: state, reason: "credential_unreadable"})
	}
	client := w.Client.Via(j.route)
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	var flags newapi.Flags
	if !j.verify {
		var f *newapi.Failure
		j.readEndpoint = newapi.CapabilitiesPath
		flags, f = cache.read(ctx, client, j.site.BaseURL, j.route.Key)
		if f != nil {
			return w.finish(ctx, j, w.readFailure(j, f))
		}
		if !flags.Enabled {
			return w.finish(ctx, j, result{state: "needs_action", reason: "feature_disabled", http: flags.HTTP})
		}
	}
	status, f := client.Status(ctx, j.site.BaseURL, credentials, j.Day, loc, w.Now)
	status, f, err = turnstileRead(ctx, w, &j, status.Endpoint, status, f, func(ctx context.Context) (newapi.Status, *outbound.Failure) {
		return client.Status(ctx, j.site.BaseURL, credentials, j.Day, loc, w.Now)
	})
	if err != nil {
		return Run{}, err
	}
	j.readEndpoint = status.Endpoint
	if f != nil {
		if f.Code == "date_mismatch" && (!j.verify || j.NewAPIDay != nil && j.NewAPIDay.Waiting) {
			return w.finish(ctx, j, result{state: "expired", reason: "past_day", http: f.HTTP, detail: f.Detail})
		}
		if j.NewAPIDay != nil && j.NewAPIDay.Waiting && w.Now().In(loc).Format(time.DateOnly) != j.Day {
			return w.finish(ctx, j, result{state: "expired", reason: "past_day", http: f.HTTP, detail: f.Detail, attemptReason: f.Code})
		}
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	if wait := w.checkNewAPIDay(&j, status, loc); wait.state != "" {
		return w.finish(ctx, j, wait)
	}
	if status.Match != nil {
		sameCredentials := j.version != nil && *j.version == j.account.Version
		if j.version != nil && !status.Monthly && !sameCredentials {
			return w.finish(ctx, j, result{state: "unknown", reason: "credential_changed", http: status.HTTP})
		}
		state := "already_signed"
		if j.version != nil && !j.duplicate {
			state = "confirmed"
			if j.accepted && sameCredentials {
				state = "signed"
				if status.Match.Reward == nil {
					status.Match.Reward = j.receiptQuota
				}
			}
		}
		var rate *newapi.QuotaRate
		if cache.baseURL == j.site.BaseURL && cache.routeKey == j.route.Key {
			rate = &cache.flags.QuotaRate
		}
		return w.finishQuota(ctx, j, state, status.HTTP, status.Match, rate, client, credentials)
	}
	if j.verify {
		return w.finish(ctx, j, w.readFailure(j, &newapi.Failure{Code: "no_record", HTTP: status.HTTP, Detail: missingRecordDetail(status, j.Day)}))
	}
	submitCtx := ctx
	if flags.Turnstile {
		token, failure, err := w.solveTurnstile(ctx, &j, flags.SiteKey)
		if err != nil {
			return Run{}, err
		}
		if failure != nil {
			return w.finish(context.WithoutCancel(ctx), j, w.readFailure(j, failure))
		}
		submitCtx = outbound.WithTurnstile(ctx, "POST", j.site.BaseURL+newapi.CheckinPath, token)
	}
	blocked, err := w.beginSubmitAt(ctx, &j, status.HTTP, newapi.CheckinPath)
	if errors.Is(err, errLease) {
		return get(ctx, w.Reader(), id)
	}
	if err != nil {
		return Run{}, err
	}
	if blocked.state != "" {
		blocked.http = status.HTTP
		return w.finish(ctx, j, blocked)
	}
	if w.Now().In(loc).Format(time.DateOnly) != j.Day {
		return w.finish(ctx, j, result{state: "expired", reason: "past_day", clearSubmit: true})
	}
	record, code, f := client.Submit(submitCtx, j.site.BaseURL, credentials, status.Daily)
	if !flags.Turnstile && safeTurnstileRejection(f) && w.hasVerification(ctx) {
		retryCtx, blocked, err := w.retryTurnstile(ctx, &j, f, newapi.CheckinPath, flags.SiteKey)
		if err != nil {
			return Run{}, err
		}
		if blocked.state != "" {
			return w.finish(context.WithoutCancel(ctx), j, blocked)
		}
		record, code, f = client.Submit(retryCtx, j.site.BaseURL, credentials, status.Daily)
	}
	received := w.Now()
	if f != nil && f.Code == "settings_unavailable" {
		// The local settings read failed before the POST reached the transport.
		o := w.readFailure(j, f)
		o.clearSubmit = true
		return w.finish(ctx, j, o)
	}
	o := result{state: "verifying", http: code}
	if f != nil {
		o.reason, o.detail, o.challenge, o.network = f.Code, f.Detail, f.Challenge, f.Network
		if f.UncertainWrite {
			o.state = "unknown"
		} else if f.NeedsAction() {
			o.state = "needs_action"
			o.clearSubmit = true
		}
		if f.RetryAfter > 0 {
			at := w.Now().Add(f.RetryAfter).Unix()
			o.next = &at
		}
	} else if record.Day == "" {
		if j.started.In(loc).Format(time.DateOnly) == j.Day && received.In(loc).Format(time.DateOnly) == j.Day {
			o.reason, o.accepted, o.receiptQuota = "accepted", true, record.Reward
		} else {
			o.reason, o.detail = "date_mismatch", "回执未提供 data.checkin_date，提交跨越站点午夜"
		}
	} else if record.Day != j.Day {
		o.reason, o.day = "date_mismatch", record.Day
		o.detail = "data.checkin_date = " + record.Day + "，任务目标日期为 " + j.Day
		if record.Reward != nil {
			o.detail += "，data.quota_awarded = " + strconv.FormatInt(*record.Reward, 10)
		}
		if j.NewAPIDay == nil && previousDay(j.Day, record.Day) {
			j.NewAPIDay = &NewAPIDay{Waiting: true}
		}
	} else {
		return w.finishQuota(ctx, j, "signed", code, &record, &flags.QuotaRate, client, credentials)
	}
	r, err := w.finish(context.WithoutCancel(ctx), j, o)
	if err != nil || o.state != "verifying" || r.State != "verifying" || r.NextTry != nil || ctx.Err() != nil {
		return r, err
	}
	return w.process(ctx, id, "auto", cache, &j)
}

func (w Runner) finishQuota(ctx context.Context, j claim, state string, httpCode int, record *newapi.Record, rate *newapi.QuotaRate, client *newapi.Client, credentials newapi.Credentials) (Run, error) {
	if rate == nil && record.Reward != nil && *record.Reward != 0 {
		rate = new(client.QuotaRate(ctx, j.site.BaseURL))
	}
	var reward *string
	if rate != nil {
		reward = rate.RewardUSD(record.Reward)
	} else if record.Reward != nil {
		reward = new("0")
	}
	r, err := w.finish(ctx, j, result{state: state, http: httpCode, record: record,
		rewardValue: reward, rewardSource: quotaUSD})
	r.rewardChecked = true
	if r.justSucceeded {
		ctx, cancel := postCheckinContext(ctx)
		defer cancel()
		quota, f := client.Balance(ctx, j.site.BaseURL, credentials)
		var b service.AccountBalance
		if f == nil {
			b.Quota = &quota
			if rate == nil {
				rate = new(client.QuotaRate(ctx, j.site.BaseURL))
			}
			if usd, ok := rate.USD(big.NewInt(quota)); ok {
				b.USD = &usd
			} else {
				b.Reason = "quota_rate_unavailable"
			}
		}
		w.saveBalance(ctx, j, b, f)
	}
	return r, err
}

type AccountTest struct {
	network        outbound.NetworkError
	Detail         string          `json:"detail,omitempty"`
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
	var a service.Account
	var s service.Site
	err := w.Read(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = service.AccountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		s, err = service.SiteByID(ctx, tx, a.SiteID)
		return err
	})
	if err != nil {
		return r, err
	}
	started := w.Now()
	r, err = w.testAccount(ctx, s, a)
	if err == nil {
		w.logAccountTest(ctx, s, a, r, started)
	}
	return r, err
}

func (w Runner) testAccount(ctx context.Context, s service.Site, a service.Account) (AccountTest, error) {
	r := AccountTest{AccountID: a.ID}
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
			r.Status, r.Challenge, r.network = f.Code, f.Challenge, f.Network
		case state.Signed:
			r.Status = "already_signed"
		default:
			r.Status = "ready"
		}
		return r, nil
	}
	if s.Kind == customhttp.Kind {
		return w.testCustomHTTP(ctx, s, a, route)
	}
	credentials, err := w.Credential(a)
	if err != nil {
		return r, err
	}
	client := w.Client.Via(route)
	r.Endpoint = newapi.CapabilitiesPath
	flags, f := client.Capabilities(ctx, s.BaseURL)
	if f != nil {
		r.Status, r.HTTP, r.Detail, r.Challenge, r.network = f.Code, f.HTTP, f.Detail, f.Challenge, f.Network
		return r, nil
	}
	if !flags.Enabled {
		r.Status, r.HTTP = "feature_disabled", flags.HTTP
		return r, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return r, err
	}
	state, f := client.Status(ctx, s.BaseURL, credentials, w.Now().In(loc).Format(time.DateOnly), loc, w.Now)
	r.Endpoint, r.HTTP = state.Endpoint, state.HTTP
	if f != nil {
		r.Status, r.Detail, r.Challenge, r.network = f.Code, f.Detail, f.Challenge, f.Network
		return r, nil
	}
	r.Field, r.Value = "data.checked_in", json.RawMessage(strconv.FormatBool(state.Today))
	if state.Monthly {
		r.Field = "data.stats.checked_in_today"
	}
	switch {
	case state.Match != nil:
		r.Status = "already_signed"
		if state.Monthly {
			r.Field, r.Value, r.Day = "data.stats.records[].checkin_date", nil, state.Match.Day
			if !state.Today {
				r.Detail = missingTodayFlag
			}
		}
	case state.LaterDay != "":
		r.Status, r.Detail = "date_mismatch", "原站已有晚于目标日的签到记录 "+state.LaterDay+"，请核对站点时区"
	case state.Today:
		r.Status, r.Detail = "date_mismatch", missingTodayRecord
	case flags.Turnstile:
		r.Status, r.Challenge = "interaction_required", outbound.Turnstile
	default:
		r.Status = "ready"
	}
	return r, nil
}
