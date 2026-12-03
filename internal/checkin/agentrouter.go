package checkin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/outbound"
	"signplex/internal/service"
)

func (w Runner) testAgent(ctx context.Context, site service.Site, a service.Account, route outbound.Route) (AccountTest, error) {
	r := AccountTest{AccountID: a.ID}
	s, f := w.OpenAgentSession(ctx, site, a, route)
	if f != nil {
		r.Status = f.Code
		return r, nil
	}
	defer s.Close(ctx)
	p, f := s.Profile(ctx)
	r.HTTP = p.HTTP
	if f != nil {
		r.Status, r.Challenge, r.network = f.Code, f.Challenge, f.Network
		return r, nil
	}
	if !s.HasSession() {
		r.Status = s.MissingReason()
		return r, nil
	}
	r.Status, r.SessionValid, r.VerifiedUserID = "session_valid", true, p.ID
	return r, nil
}

// Assign a real GET to the current attempt. When identity discovery precedes the logs, retain both requests.
func (w Runner) agentRead(ctx context.Context, j *claim, path string, previousHTTP int) error {
	err := w.Write(ctx, func(tx *sql.Tx) error {
		if err := j.agent.Fence(ctx, tx); err != nil {
			return err
		}
		now := w.Now().Unix()
		if err := requireChange(tx.ExecContext(ctx, "UPDATE runs SET lease_until=? WHERE id=? AND lease_id=? AND lease_until>?", now+90, j.ID, j.lease, now)); err != nil {
			return err
		}
		if j.readEndpoint == "" {
			return requireChange(tx.ExecContext(ctx, "UPDATE attempts SET endpoint=? WHERE id=? AND finished_at IS NULL", path, j.attempt))
		}
		if err := requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,result_code='session_valid',http_status=? WHERE id=? AND finished_at IS NULL", now, previousHTTP, j.attempt)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES(?,'verify',?,?,?)", j.ID, j.account.Version, now, path)
		if err != nil {
			return err
		}
		j.attempt, err = res.LastInsertId()
		return err
	})
	if err == nil {
		j.readEndpoint = path
	}
	return err
}

func (w Runner) agentFinish(ctx context.Context, j claim, o result) (Run, error) {
	ctx = context.WithoutCancel(ctx)
	if o.transaction == nil && j.agent != nil {
		o.transaction = func(tx *sql.Tx) error {
			if err := j.agent.Fence(ctx, tx); err != nil {
				return err
			}
			// A /self read can establish the ID omitted from the original login.
			if j.version != nil && *j.version == j.account.Version && j.loginSnapshot.UserID == 0 && j.agent.CurrentID() > 0 && j.agent.FromLogin(j.loginSnapshot.LoginAttempt) {
				_, err := tx.ExecContext(ctx, "UPDATE runs SET verify_config=json_set(verify_config,'$.user_id',?) WHERE id=?", j.agent.CurrentID(), j.ID)
				return err
			}
			return nil
		}
	}
	r, err := w.finish(ctx, j, o)
	if f, ok := errors.AsType[*outbound.Failure](err); ok && f.Code == "credential_changed" {
		state := "needs_action"
		if j.verify || j.State == "submitting" {
			state = "unknown"
		}
		if j.restore != "" {
			state = j.restore
		}
		return w.finish(ctx, j, result{state: state, reason: f.Code, http: o.http})
	}
	return r, err
}

func (w Runner) finishAgentEvidence(ctx context.Context, j claim, o result) (Run, error) {
	run, err := w.agentFinish(ctx, j, o)
	if run.justSucceeded {
		ctx, cancel := postCheckinContext(ctx)
		defer cancel()
		profile, f := j.agent.Profile(ctx)
		w.saveRouterBalance(ctx, j, profile.Quota, f, nil)
	}
	return run, err
}

func (w Runner) agentReadError(ctx context.Context, j claim, err error) (Run, error) {
	if errors.Is(err, errLease) {
		return get(ctx, w.DB, j.ID)
	}
	if f, ok := errors.AsType[*outbound.Failure](err); ok {
		return w.agentFinish(ctx, j, w.readFailure(j, f))
	}
	return Run{}, err
}

func (w Runner) processAgent(ctx context.Context, j claim) (Run, error) {
	loc, err := time.LoadLocation(j.Timezone)
	if err != nil {
		return Run{}, err
	}
	s, f := w.OpenAgentSession(ctx, j.site, j.account, j.route)
	if f != nil {
		return w.finish(ctx, j, w.readFailure(j, f))
	}
	defer s.Close(ctx)
	j.agent = s
	if j.verify {
		return w.verifyAgent(ctx, j, loc)
	}
	if j.account.NeedsCredentials {
		return w.agentFinish(ctx, j, result{state: "needs_action", reason: "password_rejected"})
	}
	creds, err := s.Credentials()
	if err != nil {
		return w.agentFinish(ctx, j, result{state: "needs_action", reason: "credential_unreadable"})
	}
	blocked, err := w.beginSubmitAt(ctx, &j, 0, agentrouter.LoginPath)
	if err != nil {
		return w.agentReadError(ctx, j, err)
	}
	if blocked.state != "" {
		return w.agentFinish(ctx, j, blocked)
	}
	receipt, f := s.Login(ctx, creds)
	if safeTurnstileRejection(f) && !receipt.CookieIssued && w.hasVerification(ctx) {
		retryCtx, blocked, err := w.retryTurnstile(ctx, &j, f, agentrouter.LoginPath, "")
		if err != nil {
			return w.agentReadError(ctx, j, err)
		}
		if blocked.state != "" {
			return w.agentFinish(context.WithoutCancel(ctx), j, blocked)
		}
		receipt, f = s.Login(retryCtx, creds)
		if safeTurnstileRejection(f) && !receipt.CookieIssued {
			if err := w.rejectTurnstile(context.WithoutCancel(ctx), &j, f); err != nil {
				return w.agentReadError(ctx, j, err)
			}
			return w.agentFinish(context.WithoutCancel(ctx), j, w.readFailure(j, f))
		}
	}
	return w.recordAgentLogin(ctx, j, receipt, f, loc)
}

func (w Runner) verifyAgent(ctx context.Context, j claim, loc *time.Location) (Run, error) {
	s := j.agent
	snap := j.loginSnapshot
	if j.version != nil {
		changed := *j.version != j.account.Version
		if snap.Protocol != 1 || changed && snap.UserID == 0 || !changed && !bytes.Equal(snap.LoginFingerprint, s.Snapshot().LoginFingerprint) {
			return w.agentFinish(ctx, j, result{state: "unknown", reason: "identity_unverified"})
		}
	}
	var httpCode int
	if s.CurrentID() == 0 {
		if f := s.ReadAccess(ctx, agentrouter.ProfilePath); f != nil {
			return w.agentFinish(ctx, j, w.readFailure(j, f))
		}
		if err := w.agentRead(ctx, &j, agentrouter.ProfilePath, 0); err != nil {
			return w.agentReadError(ctx, j, err)
		}
		profile, f := s.Profile(ctx)
		if f != nil {
			return w.agentFinish(ctx, j, w.readFailure(j, f))
		}
		httpCode = profile.HTTP
	}
	if snap.UserID > 0 && s.CurrentID() != snap.UserID {
		return w.agentFinish(ctx, j, w.readFailure(j, &outbound.Failure{Code: "identity_changed"}))
	}
	if j.version != nil && *j.version == j.account.Version && snap.PendingReceipt && s.FromLogin(snap.LoginAttempt) && snap.UserID == s.CurrentID() {
		run, err := w.agentFinish(ctx, j, result{state: "confirmed", reason: "login_receipt", accepted: true, day: j.Day, http: httpCode})
		if err != nil || !run.justSucceeded {
			return run, err
		}
		s.Close(ctx)
		// Classify optional log evidence against the submission, not this later identity read.
		j.started = time.Unix(j.loginStarted, 0)
		ctx, cancel := postCheckinContext(ctx)
		defer cancel()
		return w.supplementAgent(ctx, j, loc, run)
	}
	if f := s.ReadAccess(ctx, agentrouter.LogPath); f != nil {
		return w.agentFinish(ctx, j, w.readFailure(j, f))
	}
	if err := w.agentRead(ctx, &j, agentrouter.LogPath, httpCode); err != nil {
		return w.agentReadError(ctx, j, err)
	}
	e, f := s.Logs(ctx, j.Day, loc)
	if f == nil && !e.Found {
		f = &outbound.Failure{Code: "no_record", HTTP: e.HTTP, Detail: e.Detail}
	}
	if f != nil {
		return w.agentFinish(ctx, j, w.readFailure(j, f))
	}
	state := "already_signed"
	if j.version != nil && (j.loginStarted == 0 || e.At >= j.loginStarted) {
		state = "confirmed"
	}
	o := result{state: state, reason: "checkin_log", http: e.HTTP, detail: e.Detail, day: j.Day}
	if e.RewardUSD != nil {
		o.rewardValue, o.rewardSource = e.RewardUSD, "log_usd"
	}
	return w.finishAgentEvidence(ctx, j, o)
}

func (w Runner) recordAgentLogin(ctx context.Context, j claim, r agentrouter.Receipt, f *outbound.Failure, loc *time.Location) (Run, error) {
	now := w.Now()
	snap := j.loginSnapshot
	if f == nil && r.ID > 0 && snap.UserID > 0 && r.ID != snap.UserID {
		f = &outbound.Failure{Code: "identity_changed", HTTP: r.HTTP}
	}
	o := result{state: "verifying", reason: "submit_unconfirmed", http: r.HTTP}
	hasSession := j.agent.HasSession()
	if f == nil {
		hasSession = len(r.Session.Cookies) > 0 || r.Session.Bearer != ""
		if hasSession {
			snap.LoginAttempt, r.Session.LoginAttempt = j.attempt, j.attempt
		}
		if r.ID > 0 {
			snap.UserID = r.ID
		}
		needsID := j.agent.RequiresIdentity(r.ID)
		switch {
		case now.In(loc).Format(time.DateOnly) != j.Day:
			o.reason = "date_mismatch"
		case needsID:
			o.reason = "identity_unverified"
			snap.PendingReceipt = r.Checked == agentrouter.CheckedIn && hasSession
		case r.Checked == agentrouter.CheckedIn:
			o.state, o.reason, o.day, o.accepted = "confirmed", "login_receipt", j.Day, true
		default:
			o.reason = string(r.Checked)
		}
	} else {
		o.reason, o.challenge, o.detail, o.network = f.Code, f.Challenge, f.Detail, f.Network
		switch {
		case f.Code == "password_rejected":
			o.state, o.clearSubmit = "needs_action", true
		case r.Unsent:
			// These failures precede Client.Do; no bytes from this invocation were sent.
			o = w.readFailure(j, f)
			o.clearSubmit = true
		case f.Code == "identity_changed" || f.Code == "identity_unverified":
			hasSession = false
		}
		if f.RetryAfter > 0 {
			at := now.Add(f.RetryAfter).Unix()
			o.next = &at
		}
	}
	if o.state == "verifying" && !hasSession {
		o.state = "unknown"
	}
	if o.state == "verifying" && f != nil && (f.Code == "rate_limit" || f.Code == "interaction_required") {
		if f.Code == "interaction_required" {
			o.state = "unknown"
		} else {
			at := now.Add(max(time.Minute, f.RetryAfter)).Unix()
			o.next = &at
		}
	}
	persist := context.WithoutCancel(ctx)
	o.transaction = func(tx *sql.Tx) error {
		if err := j.agent.ApplyLogin(persist, tx, r, f, o.reason); err != nil {
			return err
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(persist, "UPDATE runs SET verify_config=? WHERE id=?", string(raw), j.ID)
		return err
	}
	run, err := w.agentFinish(persist, j, o)
	// Reopen the committed revision for optional reads. No network operation precedes the receipt transaction.
	j.agent.Close(ctx)
	if err != nil {
		return run, err
	}
	if run.State == "verifying" && run.NextTry == nil && ctx.Err() == nil {
		return w.process(ctx, j.ID, "auto", &probeCache{}, &j)
	}
	if run.justSucceeded {
		if !hasSession {
			w.saveBalance(persist, j, service.AccountBalance{Reason: "session_unavailable_after_login"}, nil)
			return run, nil
		}
		ctx, cancel := postCheckinContext(ctx)
		defer cancel()
		return w.supplementAgent(ctx, j, loc, run)
	}
	return run, nil
}

// Read optional details after committing the receipt. A contradictory identity is handled by Profile.
func (w Runner) supplementAgent(ctx context.Context, j claim, loc *time.Location, run Run) (Run, error) {
	s, f := w.OpenAgentSession(ctx, j.site, j.account, j.route)
	if f != nil {
		w.saveBalance(ctx, j, service.AccountBalance{}, f)
		return run, nil
	}
	defer s.Close(ctx)
	if !s.HasSession() {
		w.saveBalance(ctx, j, service.AccountBalance{Reason: s.MissingReason()}, nil)
		return run, nil
	}
	var profile agentrouter.Profile
	read := func(path string, fetch func() result) {
		if f = s.ReadAccess(ctx, path); f != nil {
			return
		}
		start := w.Now().Unix()
		o := fetch()
		if f != nil {
			o.reason, o.challenge, o.detail = f.Code, f.Challenge, f.Detail
		}
		persist := context.WithoutCancel(ctx)
		err := w.Write(persist, func(tx *sql.Tx) error {
			if err := s.Fence(persist, tx); err != nil {
				return err
			}
			if o.rewardValue != nil {
				if err := requireChange(tx.ExecContext(persist, `UPDATE runs SET reward_value=COALESCE(reward_value,?),
 reward_source=CASE WHEN reward_value IS NULL THEN ? ELSE reward_source END
 WHERE id=? AND state='confirmed' AND submit_version=? AND lease_id IS NULL`, o.rewardValue, o.rewardSource, j.ID, j.account.Version)); err != nil {
					return err
				}
			}
			if o.state == "already_signed" {
				if err := requireChange(tx.ExecContext(persist, "UPDATE runs SET state='already_signed',reason='checkin_log' WHERE id=? AND state='confirmed' AND submit_version=?", j.ID, j.account.Version)); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(persist, "INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at,endpoint,http_status,result_code,challenge,response_detail) VALUES (?,'verify',?,?,?,?,NULLIF(?,0),?,NULLIF(?,''),NULLIF(?,''))", j.ID, j.account.Version, start, w.Now().Unix(), path, o.http, o.reason, o.challenge, o.detail)
			return err
		})
		if err == nil && o.rewardValue != nil && run.RewardValue == nil {
			run.RewardValue, run.RewardSource = o.rewardValue, o.rewardSource
		}
		if err == nil && o.state == "already_signed" {
			run.State, run.Reason = "already_signed", "checkin_log"
		}
	}
	getProfile := func() result {
		profile, f = s.Profile(ctx)
		return result{http: profile.HTTP, reason: "session_valid"}
	}
	if s.CurrentID() == 0 {
		read(agentrouter.ProfilePath, getProfile)
		if f != nil && f.Code == "identity_changed" {
			return get(context.WithoutCancel(ctx), w.DB, j.ID)
		}
		if f != nil {
			w.saveBalance(ctx, j, service.AccountBalance{}, f)
			return run, nil
		}
	}
	read(agentrouter.LogPath, func() result {
		var e agentrouter.LogEvidence
		e, f = s.Logs(ctx, j.Day, loc)
		o := result{http: e.HTTP, detail: e.Detail, reason: "no_record"}
		if f == nil && e.Found {
			o.reason = "checkin_log"
			if e.RewardUSD != nil {
				o.rewardValue, o.rewardSource = e.RewardUSD, "log_usd"
			}
			if e.At < j.started.Unix() {
				o.state = "already_signed"
			}
		}
		return o
	})
	if run.State == "already_signed" {
		return run, nil
	}
	if f != nil && (f.RetryAfter > 0 || f.Code == "rate_limit" || f.Code == "interaction_required" || f.Code == "identity_changed") {
		w.saveBalance(ctx, j, service.AccountBalance{}, f)
		return run, nil
	}
	if profile.ID == 0 {
		read(agentrouter.ProfilePath, getProfile)
	} else {
		f = nil // The identity read already supplied the post-login balance.
	}
	w.saveRouterBalance(ctx, j, profile.Quota, f, nil)
	return run, nil
}
