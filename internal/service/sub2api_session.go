package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/sub2api"
)

// PanelSession uses the effective route of one account throughout an operation.
type PanelSession struct {
	config  Config
	site    Site
	account Account
	client  *sub2api.Client
	checked panelAccess // valid after an explicitly unsigned status, consumed by Submit
}

type panelAccess struct {
	token    string
	revision int
}

func (c Config) Panel(site Site, a Account, route outbound.Route) *PanelSession {
	return &PanelSession{config: c, site: site, account: a, client: sub2api.New(site.BaseURL, route, c.UserAgent)}
}

type sessionState struct {
	accessBox, refreshBox                  []byte
	version, revision, failures            int
	expires, due, lease, siteDelay, userID int64
	terminal, checkID                      bool
	result                                 string
}

func (p *PanelSession) state(ctx context.Context) (s sessionState, f *outbound.Failure) {
	err := p.config.DB.QueryRowContext(ctx, `SELECT a.token_box,s.refresh_box,a.credential_version,s.revision,s.failures,
 COALESCE(s.expires_at_ms,0),COALESCE(s.refresh_due_ms,0),COALESCE(s.lease_until_ms,0),c.refresh_not_before_ms,
 COALESCE(s.user_id,0),s.needs_credentials,s.check_identity,s.refresh_result
 FROM accounts a JOIN sub2api_sessions s ON s.account_id=a.id JOIN sub2api_checkin_configs c ON c.site_id=a.site_id
 JOIN sites t ON t.id=a.site_id WHERE a.id=? AND t.base_url=?`, p.account.ID, p.site.BaseURL).
		Scan(&s.accessBox, &s.refreshBox, &s.version, &s.revision, &s.failures, &s.expires, &s.due, &s.lease, &s.siteDelay, &s.userID, &s.terminal, &s.checkID, &s.result)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return s, &outbound.Failure{Code: "config_changed"}
	case err != nil:
		return s, &outbound.Failure{Code: "settings_unavailable"}
	case s.version != p.account.Version:
		return s, &outbound.Failure{Code: "credential_changed"}
	case s.terminal:
		return s, &outbound.Failure{Code: s.result}
	}
	return s, nil
}

func delayUntil(ms, now int64) time.Duration {
	return time.Duration(min(max(ms-now, 0), int64((24*time.Hour).Milliseconds()))) * time.Millisecond
}

// A forced refresh applies only to the revision that received a 401.
func (p *PanelSession) ready(ctx context.Context, failedRevision int) (sessionState, *outbound.Failure) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for {
		s, f := p.state(ctx)
		if f != nil {
			return s, f
		}
		now := p.config.Now().UnixMilli()
		force := failedRevision == s.revision
		expired := s.expires > 0 && s.expires <= now
		if len(s.refreshBox) == 0 {
			if force || expired {
				return s, &outbound.Failure{Code: "auth_invalid", HTTP: 401}
			}
			return s, nil
		}
		if !force && (failedRevision > 0 || (!expired && (s.due == 0 || s.due > now))) {
			return s, nil
		}
		if s.failures > 0 && s.due > now {
			return s, &outbound.Failure{Code: s.result, RetryAfter: delayUntil(s.due, now)}
		}
		if s.siteDelay > now {
			return s, &outbound.Failure{Code: "rate_limit", HTTP: 429, RetryAfter: delayUntil(s.siteDelay, now)}
		}
		if s.lease <= now {
			owner := secret.ID()
			res, err := p.config.DB.ExecContext(ctx, `UPDATE sub2api_sessions SET refresh_owner=?,lease_until_ms=?
   WHERE account_id=? AND revision=? AND needs_credentials=0 AND COALESCE(lease_until_ms,0)<=?
   AND (failures=0 OR refresh_due_ms<=?)`, owner, now+45000, p.account.ID, s.revision, now, now)
			if err != nil {
				return s, &outbound.Failure{Code: "settings_unavailable"}
			}
			if n, _ := res.RowsAffected(); n == 1 {
				if f = p.exchange(ctx, s, owner); f != nil {
					return s, f
				}
				// The exchange or a competing manual replacement has committed.
				return p.state(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return s, &outbound.Failure{Code: "session_busy"}
		case <-time.After(75 * time.Millisecond):
		}
	}
}

func terminalSession(code string) bool {
	switch code {
	case "refresh_invalid", "session_binding", "session_revoked", "identity_changed", "credential_unreadable":
		return true
	}
	return false
}

func (p *PanelSession) exchange(parent context.Context, s sessionState, owner string) *outbound.Failure {
	// Rotating tokens are consumed by the upstream. Finish persisting the response even if the caller leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer cancel()
	token, err := p.config.Vault.Token("refresh/"+p.site.ID, p.account.ID, s.refreshBox)
	var tokens sub2api.Tokens
	var failure *outbound.Failure
	if err != nil {
		failure = &outbound.Failure{Code: "credential_unreadable"}
	} else {
		tokens, failure = p.client.Refresh(ctx, token)
	}
	if failure != nil && failure.Code == "auth_invalid" {
		failure = &outbound.Failure{Code: "refresh_invalid", HTTP: failure.HTTP}
	}
	now := p.config.Now().UnixMilli()
	var next int64
	save := func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		if failure != nil {
			terminal := terminalSession(failure.Code)
			delay := max(time.Minute<<min(s.failures, 6), failure.RetryAfter)
			next = now + delay.Milliseconds()
			res, err = tx.ExecContext(ctx, `UPDATE sub2api_sessions SET refresh_owner=NULL,lease_until_ms=NULL,last_refresh_ms=?,refresh_result=?,
    refresh_due_ms=?,failures=failures+1,needs_credentials=? WHERE account_id=? AND revision=? AND refresh_owner=?`,
				now, failure.Code, next, terminal, p.account.ID, s.revision, owner)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errSessionSuperseded
			}
			if failure.Code == "rate_limit" {
				_, err = tx.ExecContext(ctx, "UPDATE sub2api_checkin_configs SET refresh_not_before_ms=MAX(refresh_not_before_ms,?) WHERE site_id=?", next, p.site.ID)
			}
			return err
		}
		ttl := tokens.ExpiresIn * 1000
		scope := "refresh/" + p.site.ID
		res, err = tx.ExecContext(ctx, `UPDATE sub2api_sessions SET refresh_box=?,refresh_fingerprint=?,expires_at_ms=?,refresh_due_ms=?,revision=revision+1,
   refresh_owner=NULL,lease_until_ms=NULL,last_refresh_ms=?,refresh_result='refreshed',failures=0,check_identity=(user_id IS NOT NULL)
   WHERE account_id=? AND revision=? AND refresh_owner=?`,
			p.config.Vault.Seal(scope, p.account.ID, tokens.Refresh), p.config.Vault.Fingerprint(scope, tokens.Refresh), now+ttl, now+ttl-min(int64(120000), ttl/5), now, p.account.ID, s.revision, owner)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errSessionSuperseded
		}
		res, err = tx.ExecContext(ctx, "UPDATE accounts SET token_box=?,token_fingerprint=? WHERE id=? AND credential_version=?",
			p.config.Vault.Seal(p.site.ID, p.account.ID, tokens.Access), p.config.Vault.Fingerprint(p.site.ID, tokens.Access), p.account.ID, s.version)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return errSessionSuperseded
			}
		}
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		err = p.config.Write(ctx, save)
		if errors.Is(err, errSessionSuperseded) {
			return nil
		}
		if err == nil {
			if failure != nil && p.config.Logger != nil {
				level := slog.LevelWarn
				attrs := []slog.Attr{slog.String("site_id", p.site.ID), slog.String("account_id", p.account.ID),
					slog.Int("credential_version", s.version), slog.String("reason", failure.Code)}
				if !terminalSession(failure.Code) {
					level = slog.LevelDebug
					attrs = append(attrs, slog.Time("next_try_at", time.UnixMilli(next).UTC()))
				}
				if failure.HTTP > 0 {
					attrs = append(attrs, slog.Int("http_status", failure.HTTP))
				}
				if failure.Network.Cause != "" {
					attrs = append(attrs, slog.String("network_cause", failure.Network.Cause))
				}
				p.config.Logger.LogAttrs(ctx, level, "session refresh failed", attrs...)
			}
			return failure
		}
		if ctx.Err() != nil {
			break
		}
	}
	return &outbound.Failure{Code: "settings_unavailable"}
}

var errSessionSuperseded = errors.New("会话已更新")

func (p *PanelSession) markTerminal(ctx context.Context, revision int, code string) *outbound.Failure {
	res, err := p.config.DB.ExecContext(ctx, `UPDATE sub2api_sessions SET needs_credentials=1,refresh_result=?,revision=revision+1,
		refresh_owner=NULL,lease_until_ms=NULL WHERE account_id=? AND revision=?`, code, p.account.ID, revision)
	if err != nil {
		return &outbound.Failure{Code: "settings_unavailable"}
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &outbound.Failure{Code: "credential_changed"}
	}
	if p.config.Logger != nil {
		p.config.Logger.WarnContext(ctx, "session needs credentials", "site_id", p.site.ID, "account_id", p.account.ID,
			"credential_version", p.account.Version, "reason", code)
	}
	return &outbound.Failure{Code: code}
}

const profilePath = "/api/v1/auth/me"

func (p *PanelSession) identify(ctx context.Context, s sessionState, r sub2api.Response) *outbound.Failure {
	id, ok := sub2api.UserID(r)
	if !ok {
		return &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	if s.userID != 0 && s.userID != id {
		return p.markTerminal(ctx, s.revision, "identity_changed")
	}
	res, err := p.config.DB.ExecContext(ctx, `UPDATE sub2api_sessions SET user_id=?,check_identity=0 WHERE account_id=? AND revision=? AND needs_credentials=0 AND (user_id IS NULL OR user_id=?)`, id, p.account.ID, s.revision, id)
	if err != nil {
		return &outbound.Failure{Code: "settings_unavailable"}
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &outbound.Failure{Code: "credential_changed"}
	}
	return nil
}

func (p *PanelSession) read(ctx context.Context, path string) (sub2api.Response, panelAccess, *outbound.Failure) {
	failedRevision := 0
	for attempt := 0; ; attempt++ {
		s, f := p.ready(ctx, failedRevision)
		if f != nil {
			return sub2api.Response{}, panelAccess{}, f
		}
		token, err := p.config.Vault.Token(p.site.ID, p.account.ID, s.accessBox)
		if err != nil {
			return sub2api.Response{}, panelAccess{}, &outbound.Failure{Code: "credential_unreadable"}
		}
		var r sub2api.Response
		if s.checkID && path != profilePath {
			r, f = p.client.Request(ctx, "GET", profilePath, token, nil)
			if f == nil {
				f = p.identify(ctx, s, r)
			}
		}
		if f == nil {
			r, f = p.client.Request(ctx, "GET", path, token, nil)
			if f == nil {
				if path == profilePath {
					f = p.identify(ctx, s, r)
				} else {
					// A session can be revoked or manually replaced while the GET is in flight.
					_, f = p.state(ctx)
				}
			}
		}
		if f == nil {
			return r, panelAccess{token: token, revision: s.revision}, nil
		}
		if terminalSession(f.Code) && f.Code != "identity_changed" {
			marked := p.markTerminal(ctx, s.revision, f.Code)
			marked.HTTP = f.HTTP
			f = marked
		}
		if f.Code == "credential_changed" && attempt == 0 {
			failedRevision = s.revision
			continue
		}
		if f.Code != "auth_invalid" || attempt == 1 || len(s.refreshBox) == 0 {
			return r, panelAccess{}, f
		}
		failedRevision = s.revision
	}
}

func (p *PanelSession) Status(ctx context.Context, c sub2api.Config, day string, loc *time.Location) (sub2api.Status, *outbound.Failure) {
	start := p.config.Now().In(loc).Format(time.DateOnly)
	p.checked = panelAccess{}
	r, access, f := p.read(ctx, checkinrule.StatusPath(c.StatusPath, day))
	if f != nil {
		return sub2api.Status{HTTP: f.HTTP}, f
	}
	status, f := c.Status(r, day, start, p.config.Now().In(loc).Format(time.DateOnly))
	if f == nil && !status.Signed {
		p.checked = access
	}
	return status, f
}
func (p *PanelSession) Submit(ctx context.Context, c sub2api.Config) (sub2api.Receipt, *outbound.Failure, int) {
	if p.checked.token == "" {
		return sub2api.Receipt{}, &outbound.Failure{Code: "credential_changed"}, 0
	}
	var body []byte
	if c.EmptyJSON {
		body = []byte("{}")
	}
	access := p.checked
	p.checked = panelAccess{}
	r, f := p.client.Request(ctx, "POST", c.SubmitPath, access.token, body)
	if f != nil && terminalSession(f.Code) {
		f = p.markTerminal(ctx, access.revision, f.Code)
		f.HTTP = r.HTTP
	}
	receipt := c.Receipt(r, f)
	receipt.Reward = outbound.TurnstileSafeValue(ctx, receipt.Reward)
	return receipt, f, r.HTTP
}
func (p *PanelSession) Balance(ctx context.Context) (string, *outbound.Failure) {
	r, _, f := p.read(ctx, profilePath)
	if f != nil {
		return "", f
	}
	b, ok := sub2api.Balance(r)
	if !ok {
		return "", &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	return b, nil
}

// RefreshDue runs independently of check-in scheduling. Each site refreshes its accounts in order.
func (c Config) RefreshDue(ctx context.Context) error {
	now := c.Now().UnixMilli()
	rows, err := c.DB.QueryContext(ctx, `SELECT t.id,a.id FROM accounts a JOIN sites t ON a.site_id=t.id
 JOIN sub2api_sessions s ON s.account_id=a.id JOIN sub2api_checkin_configs k ON k.site_id=t.id
 WHERE a.enabled AND t.enabled AND s.refresh_box IS NOT NULL AND s.needs_credentials=0
 AND s.refresh_due_ms<=? AND k.refresh_not_before_ms<=? AND COALESCE(s.lease_until_ms,0)<=? ORDER BY s.refresh_due_ms,a.id`, now, now, now)
	if err != nil {
		return err
	}
	sites := make(map[string][]string)
	for rows.Next() {
		var siteID, id string
		if err = rows.Scan(&siteID, &id); err != nil {
			rows.Close()
			return err
		}
		sites[siteID] = append(sites[siteID], id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var group sync.WaitGroup
	var lock sync.Mutex
	workers := make(chan struct{}, 4)
	for _, ids := range sites {
		workers <- struct{}{}
		group.Go(func() {
			defer func() { <-workers }()
			for _, id := range ids {
				if e := c.refreshDueAccount(ctx, id); e != nil {
					lock.Lock()
					err = errors.Join(err, e)
					lock.Unlock()
					if ctx.Err() != nil {
						return
					}
				}
			}
		})
	}
	group.Wait()
	return err
}
func (c Config) refreshDueAccount(ctx context.Context, id string) error {
	a, err := AccountByID(ctx, c.DB, id)
	if err != nil {
		return err
	}
	site, err := SiteByID(ctx, c.DB, a.SiteID)
	if err != nil {
		return err
	}
	if !a.Enabled || !site.Enabled {
		return nil
	}
	route, err := c.ProxyRoute(ctx, a.EffectiveProxyID(site))
	if err != nil {
		return err
	}
	p := c.Panel(site, a, route)
	defer route.Close()
	session, f := p.ready(ctx, 0)
	if f == nil && session.checkID {
		_, _, _ = p.read(ctx, profilePath)
	}
	return ctx.Err()
}
