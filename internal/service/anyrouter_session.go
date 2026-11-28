package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/customhttp"
	"signplex/internal/outbound"
	"signplex/internal/routersession"
	"signplex/internal/secret"
)

const anyRouterBearerScope = "anyrouter/bearer/"

func (c Config) sealCredentials(site Site, a *Account, input AccountTokens) (box, fingerprint []byte, err error) {
	if site.Kind == customhttp.Kind {
		return c.sealCustomCredentials(site, a, input)
	}
	if input.CustomCredentials != nil {
		return nil, nil, InvalidInput("自定义凭据仅用于自定义 HTTP 账号")
	}
	if input.AccessToken != nil {
		if site.Kind != anyrouter.Kind {
			return nil, nil, InvalidInput("access_token 字段仅用于 AnyRouter 账号")
		}
		if input.Token != "" || input.Cookie != "" {
			return nil, nil, InvalidInput("AnyRouter 账号请只填写一个凭据字段")
		}
		input.Token = *input.AccessToken
	}
	if site.Kind == agentrouter.Kind {
		return c.sealAgentCredentials(*a, input)
	}
	if input.Username != nil || input.Password != nil {
		return nil, nil, InvalidInput("只有 AgentRouter 账号使用用户名和密码")
	}
	if site.Kind == anyrouter.Kind {
		if input.Cookie != "" && input.Token != "" || input.Refresh != "" || input.AuthToken != "" || input.ExpiresAt != nil {
			return nil, nil, InvalidInput("AnyRouter 账号请填写一种凭据：Access Token 或 Cookie")
		}
		var credential anyrouter.Credential
		if input.Cookie != "" {
			credential.Cookies, err = routersession.ImportCookie(input.Cookie)
		} else {
			credential, err = anyrouter.ParseCredential(input.Token)
		}
		if err != nil {
			return nil, nil, InvalidInput(err.Error())
		}
		if credential.Bearer != "" {
			a.AnyRouterAuth = anyrouter.BearerAuth
			scope := anyRouterBearerScope + site.ID
			return c.Vault.Seal(scope, a.ID, credential.Bearer), c.Vault.Fingerprint(scope, credential.Bearer), nil
		}
		a.AnyRouterAuth = anyrouter.CookieAuth
		box, fingerprint = c.sealCookieState(*a, credential.Cookies)
		return box, fingerprint, nil
	}
	token, err := input.access(site.Kind)
	if err != nil {
		return nil, nil, err
	}
	return c.Vault.Seal(site.ID, a.ID, token), c.Vault.Fingerprint(site.ID, token), nil
}

func (c Config) sealCookieState(a Account, state routersession.State) ([]byte, []byte) {
	scope := "cookie/" + a.SiteID
	raw := state.Encode()
	fpScope := scope
	// Two accounts whose upstream cleared every cookie can both retain the deletion.
	if len(state) == 0 {
		fpScope += "/" + a.ID
	}
	return c.Vault.Seal(scope, a.ID, raw), c.Vault.Fingerprint(fpScope, raw)
}

func (c Config) importAnyRouterSession(ctx context.Context, tx *sql.Tx, a *Account) error {
	now := c.Now().Unix()
	a.CookieUpdated, a.CookieStatus = &now, "unverified"
	_, err := tx.ExecContext(ctx, `INSERT INTO anyrouter_sessions(account_id,updated_at,auth_mode,reason) VALUES (?,?,?,'unverified')
 ON CONFLICT(account_id) DO UPDATE SET updated_at=excluded.updated_at,auth_mode=excluded.auth_mode,revision=revision+1,reason='unverified',
 owner=NULL,lease_until=NULL,needs_credentials=0`, a.ID, now, a.AnyRouterAuth)
	return err
}

type AnyRouterSession struct {
	config     Config
	account    Account
	owner      string
	revision   int
	verifiedID int64 // Identity confirmed by /self during this operation.
	client     *anyrouter.Client
}

func cookieFailure(code string) *outbound.Failure { return &outbound.Failure{Code: code} }

func sessionWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return cookieFailure("credential_changed")
	}
	return err
}
func cookieError(err error) *outbound.Failure {
	if err == nil {
		return nil
	}
	var f *outbound.Failure
	if errors.As(err, &f) {
		return f
	}
	return cookieFailure("session_unavailable")
}

const cookieLeaseSeconds = 45

func (c Config) OpenAnyRouterSession(ctx context.Context, site Site, a Account, route outbound.Route) (*AnyRouterSession, *outbound.Failure) {
	s := &AnyRouterSession{config: c, account: a, owner: secret.ID()}
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		var credential anyrouter.Credential
		err := c.Write(ctx, func(tx *sql.Tx) error {
			current, err := AccountByID(ctx, tx, a.ID)
			if err != nil {
				return err
			}
			if current.Version != a.Version {
				return cookieFailure("credential_changed")
			}
			if current.NeedsCredentials {
				return cookieFailure(current.CookieStatus)
			}
			now := c.Now().Unix()
			err = tx.QueryRowContext(ctx, `UPDATE anyrouter_sessions SET owner=?,lease_until=?
 WHERE account_id=? AND COALESCE(lease_until,0)<=? RETURNING revision`, s.owner, now+cookieLeaseSeconds, a.ID, now).Scan(&s.revision)
			if errors.Is(err, sql.ErrNoRows) {
				return cookieFailure("session_busy")
			}
			if err != nil {
				return err
			}
			scope := "cookie/" + site.ID
			if current.AnyRouterAuth == anyrouter.BearerAuth {
				scope = anyRouterBearerScope + site.ID
			}
			raw, err := c.Vault.Token(scope, a.ID, current.Box)
			if err != nil || raw == "" {
				return cookieFailure("credential_unreadable")
			}
			if current.AnyRouterAuth == anyrouter.BearerAuth {
				credential.Bearer = raw
			} else if json.Unmarshal([]byte(raw), &credential.Cookies) != nil {
				return cookieFailure("credential_unreadable")
			}
			s.account = current
			return nil
		})
		f := cookieError(err)
		if f == nil {
			s.client = anyrouter.New(site.BaseURL, route, credential, c.UserAgent, c.Now, s.renew, s.save)
			return s, nil
		}
		if f.Code != "session_busy" {
			return nil, f
		}
		select {
		case <-ctx.Done():
			return nil, f
		case <-deadline.C:
			return nil, f
		case <-time.After(125 * time.Millisecond):
		}
	}
}

func (s *AnyRouterSession) Close(ctx context.Context) {
	_, _ = s.config.DB.ExecContext(context.WithoutCancel(ctx), "UPDATE anyrouter_sessions SET owner=NULL,lease_until=NULL WHERE account_id=? AND owner=?", s.account.ID, s.owner)
}

const cookieFence = ` WHERE account_id=? AND owner=? AND revision=? AND lease_until>? AND
 EXISTS(SELECT 1 FROM accounts WHERE id=account_id AND credential_version=?)`

func (s *AnyRouterSession) update(ctx context.Context, tx *sql.Tx, fields string, args ...any) error {
	args = append(args, s.account.ID, s.owner, s.revision, s.config.Now().Unix(), s.account.Version)
	return sessionWrite(tx.ExecContext(ctx, "UPDATE anyrouter_sessions SET "+fields+cookieFence, args...))
}

// Fence is also checked in the transaction that records each POST.
func (s *AnyRouterSession) Fence(ctx context.Context, tx *sql.Tx) error {
	return s.update(ctx, tx, "lease_until=?", s.config.Now().Unix()+cookieLeaseSeconds)
}

func (s *AnyRouterSession) renew(ctx context.Context) *outbound.Failure {
	return cookieError(s.config.Write(ctx, func(tx *sql.Tx) error { return s.Fence(ctx, tx) }))
}

func (s *AnyRouterSession) save(ctx context.Context, state routersession.State) *outbound.Failure {
	box, fp := s.config.sealCookieState(s.account, state)
	err := s.config.Write(ctx, func(tx *sql.Tx) error {
		if err := s.update(ctx, tx, "revision=revision+1,updated_at=?", s.config.Now().Unix()); err != nil {
			return err
		}
		// A logout can leave the same non-authentication cookies on multiple accounts.
		// Still persist the deletion, even when another account already owns that fingerprint.
		scoped := s.config.Vault.Fingerprint("cookie/"+s.account.SiteID+"/"+s.account.ID, state.Encode())
		return sessionWrite(tx.ExecContext(ctx, `UPDATE accounts SET token_box=?,token_fingerprint=CASE
 WHEN EXISTS(SELECT 1 FROM accounts WHERE site_id=? AND id<>? AND token_fingerprint=?) THEN ? ELSE ? END
 WHERE id=? AND credential_version=?`, box, s.account.SiteID, s.account.ID, fp, scoped, fp, s.account.ID, s.account.Version))
	})
	if err == nil {
		s.revision++
	}
	return cookieError(err)
}

func (s *AnyRouterSession) recordFailure(ctx context.Context, f *outbound.Failure) *outbound.Failure {
	if f == nil {
		return nil
	}
	switch f.Code {
	case "auth_invalid", "session_invalid", "cookie_missing", "identity_changed", "interaction_required", "remote_user_id_required", "remote_user_id_invalid":
		needs := f.Code == "auth_invalid" || f.Code == "session_invalid" || f.Code == "cookie_missing" || f.Code == "identity_changed" && s.account.VerifiedUserID != 0
		ctx = context.WithoutCancel(ctx)
		err := s.config.Write(ctx, func(tx *sql.Tx) error {
			return s.update(ctx, tx, "reason=?,needs_credentials=?", f.Code, needs)
		})
		if err != nil {
			return cookieError(err)
		}
	}
	return f
}

func (s *AnyRouterSession) Profile(ctx context.Context) (anyrouter.Profile, *outbound.Failure) {
	s.verifiedID = 0
	expected := s.account.VerifiedUserID
	if expected == 0 {
		expected = s.account.RemoteUserID
	}
	p, f := s.client.Profile(ctx, expected)
	if f != nil {
		if f.Code == "identity_changed" && s.account.VerifiedUserID == 0 {
			f = &outbound.Failure{Code: "remote_user_id_invalid", HTTP: p.HTTP}
		}
		return p, s.recordFailure(ctx, f)
	}
	err := s.config.Write(ctx, func(tx *sql.Tx) error {
		return s.update(ctx, tx, "verified_user_id=?,reason='session_valid',needs_credentials=0", p.ID)
	})
	if err != nil {
		return p, cookieError(err)
	}
	s.verifiedID, s.account.VerifiedUserID = p.ID, p.ID
	return p, nil
}

func (s *AnyRouterSession) Status(ctx context.Context, cfg anyrouter.Config, day string, loc *time.Location) (checkinrule.Status, *outbound.Failure) {
	state, f := s.client.Status(ctx, s.verifiedID, cfg, day, loc)
	if f == nil {
		f = s.renew(ctx)
	}
	return state, s.recordFailure(ctx, f)
}

func (s *AnyRouterSession) Submit(ctx context.Context, path, rewardField string) (anyrouter.Receipt, *outbound.Failure) {
	r, f := s.client.Submit(ctx, s.verifiedID, path, rewardField)
	if fence := s.renew(context.WithoutCancel(ctx)); fence != nil {
		return anyrouter.Receipt{HTTP: r.HTTP}, fence
	}
	return r, s.recordFailure(ctx, f)
}
