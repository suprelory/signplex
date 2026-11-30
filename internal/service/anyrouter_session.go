package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/customhttp"
	"signplex/internal/outbound"
	"signplex/internal/secret"
)

func (c Config) sealCredentials(site Site, a *Account, input AccountTokens) (box, fingerprint []byte, err error) {
	if site.Kind == customhttp.Kind {
		return c.sealCustomCredentials(site, a, input)
	}
	if input.CustomCredentials != nil {
		return nil, nil, InvalidInput("自定义凭据仅用于自定义 HTTP 账号")
	}
	if input.AccessToken != nil && site.Kind != anyrouter.Kind {
		return nil, nil, InvalidInput("access_token 字段仅用于 AnyRouter")
	}
	if site.Kind == agentrouter.Kind {
		return c.sealAgentCredentials(*a, input)
	}
	if input.Username != nil || input.Password != nil {
		return nil, nil, InvalidInput("只有 AgentRouter 账号使用用户名和密码")
	}
	if site.Kind == anyrouter.Kind {
		if input.Token != "" || input.Refresh != "" || input.AuthToken != "" || input.ExpiresAt != nil || input.AccessToken == nil {
			return nil, nil, InvalidInput("AnyRouter 请填写个人设置中的 Access Token")
		}
		if a.RemoteUserID <= 0 {
			return nil, nil, InvalidInput("AnyRouter 账号必须填写站点用户 ID（New-Api-User）")
		}
		credential, err := anyrouter.ParseAccessToken(*input.AccessToken)
		if err != nil {
			return nil, nil, InvalidInput(err.Error())
		}
		scope := "anyrouter/access-token/" + site.ID
		return c.Vault.Seal(scope, a.ID, credential.Token), c.Vault.Fingerprint(scope, credential.Token), nil
	}
	token, err := input.access(site.Kind)
	if err != nil {
		return nil, nil, err
	}
	return c.Vault.Seal(site.ID, a.ID, token), c.Vault.Fingerprint(site.ID, token), nil
}

func (c Config) importAnyRouterSession(ctx context.Context, tx *sql.Tx, a *Account) error {
	now := c.Now().Unix()
	a.CredentialUpdated, a.SessionStatus = &now, "unverified"
	_, err := tx.ExecContext(ctx, `INSERT INTO anyrouter_sessions(account_id,updated_at,reason) VALUES (?,?,'unverified')
 ON CONFLICT(account_id) DO UPDATE SET updated_at=excluded.updated_at,revision=revision+1,reason='unverified',
 owner=NULL,lease_until=NULL,needs_credentials=0`, a.ID, now)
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
				return sessionFailure("credential_changed")
			}
			if current.RemoteUserID <= 0 {
				return sessionFailure("remote_user_id_required")
			}
			if current.NeedsCredentials {
				return sessionFailure(current.SessionStatus)
			}
			now := c.Now().Unix()
			err = tx.QueryRowContext(ctx, `UPDATE anyrouter_sessions SET owner=?,lease_until=?
 WHERE account_id=? AND COALESCE(lease_until,0)<=? RETURNING revision`, s.owner, now+sessionLeaseSeconds, a.ID, now).Scan(&s.revision)
			if errors.Is(err, sql.ErrNoRows) {
				return sessionFailure("session_busy")
			}
			if err != nil {
				return err
			}
			raw, err := c.Vault.Token("anyrouter/access-token/"+site.ID, a.ID, current.Box)
			if err != nil {
				return sessionFailure("credential_unreadable")
			}
			credential, err = anyrouter.ParseAccessToken(raw)
			if err != nil {
				return sessionFailure("credential_unreadable")
			}
			s.account = current
			return nil
		})
		f := sessionError(err)
		if f == nil {
			s.client = anyrouter.New(site.BaseURL, route, credential, c.UserAgent, c.Now, s.renew)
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

func (s *AnyRouterSession) update(ctx context.Context, tx *sql.Tx, fields string, args ...any) error {
	args = append(args, s.account.ID, s.owner, s.revision, s.config.Now().Unix(), s.account.Version)
	return sessionWrite(tx.ExecContext(ctx, "UPDATE anyrouter_sessions SET "+fields+sessionFence, args...))
}

// Fence is also checked in the transaction that records each POST.
func (s *AnyRouterSession) Fence(ctx context.Context, tx *sql.Tx) error {
	return s.update(ctx, tx, "lease_until=?", s.config.Now().Unix()+sessionLeaseSeconds)
}

func (s *AnyRouterSession) renew(ctx context.Context) *outbound.Failure {
	return sessionError(s.config.Write(ctx, func(tx *sql.Tx) error { return s.Fence(ctx, tx) }))
}

func (s *AnyRouterSession) recordFailure(ctx context.Context, f *outbound.Failure) *outbound.Failure {
	if f == nil {
		return nil
	}
	switch f.Code {
	case "auth_invalid", "identity_changed", "interaction_required", "remote_user_id_required", "remote_user_id_invalid":
		needs := f.Code == "auth_invalid" || f.Code == "identity_changed" && s.account.VerifiedUserID != 0
		ctx = context.WithoutCancel(ctx)
		err := s.config.Write(ctx, func(tx *sql.Tx) error {
			return s.update(ctx, tx, "reason=?,needs_credentials=?", f.Code, needs)
		})
		if err != nil {
			return sessionError(err)
		}
	}
	return f
}

func (s *AnyRouterSession) Profile(ctx context.Context) (anyrouter.Profile, *outbound.Failure) {
	s.verifiedID = 0
	expected := s.account.RemoteUserID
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
		return p, sessionError(err)
	}
	s.verifiedID, s.account.VerifiedUserID = p.ID, p.ID
	return p, nil
}

func (s *AnyRouterSession) Status(ctx context.Context, day string, loc *time.Location) (checkinrule.Status, *outbound.Failure) {
	state, f := s.client.Status(ctx, s.verifiedID, day, loc)
	if f == nil {
		f = s.renew(ctx)
	}
	return state, s.recordFailure(ctx, f)
}

func (s *AnyRouterSession) Submit(ctx context.Context) (anyrouter.Receipt, *outbound.Failure) {
	r, f := s.client.Submit(ctx, s.verifiedID)
	if fence := s.renew(context.WithoutCancel(ctx)); fence != nil {
		return anyrouter.Receipt{HTTP: r.HTTP}, fence
	}
	return r, s.recordFailure(ctx, f)
}
