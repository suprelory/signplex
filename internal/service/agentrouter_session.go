package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/outbound"
	"signplex/internal/secret"
)

func (c Config) agentCredentials(a Account) (v agentrouter.Credentials, err error) {
	raw, err := c.Vault.Token("agentrouter/password/"+a.SiteID, a.ID, a.Box)
	if err != nil || json.Unmarshal([]byte(raw), &v) != nil || strings.TrimSpace(v.Username) == "" || strings.TrimSpace(v.Password) == "" {
		return v, cookieFailure("credential_unreadable")
	}
	return v, nil
}

func (c Config) sealAgentCredentials(a Account, input AccountTokens) ([]byte, []byte, error) {
	if input.Cookie != "" || input.Token != "" || input.AuthToken != "" || input.Refresh != "" || input.ExpiresAt != nil {
		return nil, nil, InvalidInput("AgentRouter 账号只接受登录名和密码")
	}
	if input.Password == nil || strings.TrimSpace(*input.Password) == "" {
		return nil, nil, InvalidInput("请填写登录密码")
	}
	var username string
	if input.Username != nil {
		username = strings.TrimSpace(*input.Username)
	} else if len(a.Box) > 0 {
		old, err := c.agentCredentials(a)
		if err != nil {
			return nil, nil, err
		}
		username = old.Username
	}
	if username == "" {
		return nil, nil, InvalidInput("请填写用户名或邮箱")
	}
	raw, err := json.Marshal(agentrouter.Credentials{Username: username, Password: *input.Password})
	if err != nil {
		return nil, nil, err
	}
	return c.Vault.Seal("agentrouter/password/"+a.SiteID, a.ID, string(raw)), c.Vault.Fingerprint("agentrouter/login-name/"+a.SiteID, username), nil
}

func resetAgentSession(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO agentrouter_sessions(account_id,reason) VALUES (?,'session_missing')
 ON CONFLICT(account_id) DO UPDATE SET revision=revision+1,session_box=NULL,session_updated_at=NULL,owner=NULL,lease_until=NULL,
 needs_credentials=0,reason='session_missing',balance_quota=NULL,balance_usd=NULL,balance_rate_source=NULL,balance_at=NULL`, id)
	return err
}

type AgentSession struct {
	config                        Config
	account                       Account
	owner                         string
	revision                      int
	fingerprint, boundFingerprint []byte
	state                         agentrouter.Session
	client                        *agentrouter.Client
}

// LoginSnapshot pins the remote identity of a daily submission across restarts and manual credential replacements.
type LoginSnapshot struct {
	Protocol         int    `json:"protocol"`
	UserID           int64  `json:"user_id,omitempty"`
	LoginFingerprint []byte `json:"login_fingerprint"`
	// A dated receipt awaiting a /self identity check after a login name change.
	PendingReceipt bool  `json:"pending_receipt,omitempty"`
	LoginAttempt   int64 `json:"login_attempt,omitempty"`
}

func (s *AgentSession) Snapshot() LoginSnapshot {
	return LoginSnapshot{Protocol: 1, UserID: s.account.VerifiedUserID, LoginFingerprint: s.fingerprint}
}

func (s *AgentSession) HasSession() bool { return len(s.state.Cookies) > 0 || s.state.Bearer != "" }
func (s *AgentSession) FromLogin(attempt int64) bool {
	return attempt > 0 && attempt == s.state.LoginAttempt
}
func (s *AgentSession) CurrentID() int64 { return s.state.ID }
func (s *AgentSession) MissingReason() string {
	if s.account.LastLogin == nil && s.account.SessionStatus == "session_missing" {
		return "session_missing"
	}
	if s.account.SessionStatus == "session_missing" || s.account.SessionStatus == "" {
		return "session_unavailable_after_login"
	}
	return s.account.SessionStatus
}
func (s *AgentSession) Credentials() (agentrouter.Credentials, error) {
	return s.config.agentCredentials(s.account)
}
func (s *AgentSession) Login(ctx context.Context, creds agentrouter.Credentials) (agentrouter.Receipt, *outbound.Failure) {
	r, f := s.client.Login(ctx, creds)
	// A login may leave the previous verified session valid without issuing a replacement.
	if f == nil && !r.CookieIssued && len(r.Session.Cookies) == 0 && r.Session.Bearer == "" && s.state.ID > 0 && (r.ID == 0 || r.ID == s.state.ID) {
		r.Session = s.state
	}
	return r, f
}

func (c Config) OpenAgentSession(ctx context.Context, site Site, a Account, route outbound.Route) (*AgentSession, *outbound.Failure) {
	s := &AgentSession{config: c, account: a, owner: secret.ID()}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		err := c.Write(ctx, func(tx *sql.Tx) error {
			current, err := AccountByID(ctx, tx, a.ID)
			if err != nil {
				return err
			}
			if current.Version != a.Version {
				return cookieFailure("credential_changed")
			}
			now := c.Now().Unix()
			var box []byte
			err = tx.QueryRowContext(ctx, `UPDATE agentrouter_sessions SET owner=?,lease_until=? WHERE account_id=? AND COALESCE(lease_until,0)<=?
 RETURNING revision,session_box,bound_login_fingerprint,(SELECT token_fingerprint FROM accounts WHERE id=?)`,
				s.owner, now+cookieLeaseSeconds, a.ID, now, a.ID).Scan(&s.revision, &box, &s.boundFingerprint, &s.fingerprint)
			if errors.Is(err, sql.ErrNoRows) {
				return cookieFailure("session_busy")
			}
			if err != nil {
				return err
			}
			if len(box) > 0 {
				raw, e := c.Vault.Token("agentrouter/session/"+a.SiteID, a.ID, box)
				if e != nil || json.Unmarshal([]byte(raw), &s.state) != nil {
					return cookieFailure("session_unavailable")
				}
			}
			s.account = current
			return nil
		})
		f := cookieError(err)
		if f == nil {
			s.client = agentrouter.New(site.BaseURL, route, c.UserAgent, c.Now, s.renew, s.save)
			return s, nil
		}
		if f.Code != "session_busy" {
			return nil, f
		}
		select {
		case <-ctx.Done():
			return nil, f
		case <-timer.C:
			return nil, f
		case <-time.After(125 * time.Millisecond):
		}
	}
}

func (s *AgentSession) Close(ctx context.Context) {
	if s.owner == "" {
		return
	}
	_, _ = s.config.DB.ExecContext(context.WithoutCancel(ctx), "UPDATE agentrouter_sessions SET owner=NULL,lease_until=NULL WHERE account_id=? AND owner=?", s.account.ID, s.owner)
	s.owner = ""
}

func (s *AgentSession) update(ctx context.Context, tx *sql.Tx, fields string, args ...any) error {
	args = append(args, s.account.ID, s.owner, s.revision, s.config.Now().Unix(), s.account.Version)
	return sessionWrite(tx.ExecContext(ctx, "UPDATE agentrouter_sessions SET "+fields+cookieFence, args...))
}
func (s *AgentSession) Fence(ctx context.Context, tx *sql.Tx) error {
	return s.update(ctx, tx, "lease_until=?", s.config.Now().Unix()+cookieLeaseSeconds)
}
func (s *AgentSession) renew(ctx context.Context) *outbound.Failure {
	return cookieError(s.config.Write(ctx, func(tx *sql.Tx) error { return s.Fence(ctx, tx) }))
}
func (s *AgentSession) box(state agentrouter.Session) []byte {
	if len(state.Cookies) == 0 && state.Bearer == "" {
		return nil
	}
	raw, _ := json.Marshal(state)
	return s.config.Vault.Seal("agentrouter/session/"+s.account.SiteID, s.account.ID, string(raw))
}

func (s *AgentSession) save(ctx context.Context, state agentrouter.Session) *outbound.Failure {
	expired := !s.client.CanRead(state, agentrouter.ProfilePath) && !s.client.CanRead(state, agentrouter.LogPath)
	if expired {
		state = agentrouter.Session{}
	}
	err := s.config.Write(ctx, func(tx *sql.Tx) error {
		return s.update(ctx, tx, "session_box=?,revision=revision+1,session_updated_at=?,reason=CASE WHEN ? THEN 'session_expired' ELSE reason END", s.box(state), s.config.Now().Unix(), expired)
	})
	if err == nil {
		s.revision++
		s.state = state
		if expired {
			s.account.SessionStatus = "session_expired"
		}
	}
	return cookieError(err)
}

func (s *AgentSession) RequiresIdentity(id int64) bool {
	return s.account.VerifiedUserID != 0 && id == 0 && !bytes.Equal(s.boundFingerprint, s.fingerprint)
}

// ApplyLogin runs in the same transaction as the dated receipt or the transition to read-only recovery.
// The caller closes this session after commit. Later reads acquire the persisted revision.
func (s *AgentSession) ApplyLogin(ctx context.Context, tx *sql.Tx, r agentrouter.Receipt, f *outbound.Failure, result string) error {
	if f != nil {
		if r.Unsent {
			return s.Fence(ctx, tx)
		}
		switch f.Code {
		case "password_rejected", "identity_changed", "identity_unverified":
			return s.update(ctx, tx, "session_box=NULL,last_login_result=?,reason=?,needs_credentials=?,revision=revision+1,session_updated_at=?", result, f.Code, f.Code == "password_rejected", s.config.Now().Unix())
		default:
			return s.update(ctx, tx, "last_login_result=?", result)
		}
	}
	box := s.box(r.Session)
	status := "session_unavailable_after_login"
	if box != nil {
		status = "session_valid"
		if r.Session.ID == 0 {
			status = "identity_unverified"
		}
	}
	now := s.config.Now().Unix()
	return s.update(ctx, tx, `session_box=?,verified_user_id=COALESCE(NULLIF(?,0),verified_user_id),
 bound_login_fingerprint=CASE WHEN ?>0 THEN ? ELSE bound_login_fingerprint END,
 reason=?,last_login_result=?,needs_credentials=0,last_login_at=?,session_updated_at=?,revision=revision+1`, box, r.ID, r.ID, s.fingerprint, status, result, now, now)
}

func (s *AgentSession) readFailure(ctx context.Context, f *outbound.Failure, unverifiedLogin int64) *outbound.Failure {
	if f != nil && (f.Code == "session_expired" || f.Code == "identity_changed") {
		ctx = context.WithoutCancel(ctx)
		err := s.config.Write(ctx, func(tx *sql.Tx) error {
			now := s.config.Now().Unix()
			if err := s.update(ctx, tx, "session_box=NULL,reason=?,revision=revision+1,session_updated_at=?", f.Code, now); err != nil {
				return err
			}
			// Only a positively conflicting identity can invalidate a receipt that had no user ID.
			if f.Code == "identity_changed" && unverifiedLogin > 0 {
				_, err := tx.ExecContext(ctx, `UPDATE runs SET state='unknown',reason='identity_changed',remote_day=NULL,submit_ack=0,updated_at=?
 WHERE id=(SELECT run_id FROM attempts WHERE id=? AND step='submit') AND account_id=? AND submit_version=?
 AND state='confirmed' AND reason='login_receipt' AND lease_id IS NULL`, now, unverifiedLogin, s.account.ID, s.account.Version)
				return err
			}
			return nil
		})
		if err != nil {
			return cookieError(err)
		}
		s.revision++
		s.state = agentrouter.Session{}
		s.account.SessionStatus = f.Code
	}
	return f
}

// ReadAccess distinguishes an expired session from cookies restricted to another endpoint.
func (s *AgentSession) ReadAccess(ctx context.Context, path string) *outbound.Failure {
	if !s.HasSession() {
		return cookieFailure(s.MissingReason())
	}
	if s.client.CanRead(s.state, path) {
		return nil
	}
	if s.client.CanRead(s.state, agentrouter.ProfilePath) || s.client.CanRead(s.state, agentrouter.LogPath) {
		return cookieFailure("session_scope")
	}
	return s.readFailure(ctx, cookieFailure("session_expired"), 0)
}

func (s *AgentSession) Profile(ctx context.Context) (agentrouter.Profile, *outbound.Failure) {
	if f := s.ReadAccess(ctx, agentrouter.ProfilePath); f != nil {
		return agentrouter.Profile{}, f
	}
	var unverifiedLogin int64
	if s.state.ID == 0 && s.account.VerifiedUserID > 0 {
		unverifiedLogin = s.state.LoginAttempt
	}
	p, f := s.client.Profile(ctx, &s.state, s.account.VerifiedUserID)
	if f != nil {
		return p, s.readFailure(ctx, f, unverifiedLogin)
	}
	state := s.state
	state.ID = p.ID
	status := "session_valid"
	if !s.HasSession() {
		status = "session_expired"
	}
	err := s.config.Write(ctx, func(tx *sql.Tx) error {
		return s.update(ctx, tx, `verified_user_id=?,bound_login_fingerprint=?,session_box=?,reason=?,revision=revision+1`, p.ID, s.fingerprint, s.box(state), status)
	})
	if err == nil {
		s.revision++
		s.state, s.account.VerifiedUserID, s.boundFingerprint, s.account.SessionStatus = state, p.ID, s.fingerprint, status
	}
	return p, cookieError(err)
}

func (s *AgentSession) Logs(ctx context.Context, day string, loc *time.Location) (agentrouter.LogEvidence, *outbound.Failure) {
	if f := s.ReadAccess(ctx, agentrouter.LogPath); f != nil {
		return agentrouter.LogEvidence{}, f
	}
	log, f := s.client.Logs(ctx, &s.state, day, loc)
	return log, s.readFailure(ctx, f, 0)
}

type AgentBalance struct {
	Quota      *int64  `json:"quota,string"`
	USD        *string `json:"balance_usd"`
	RateSource string  `json:"rate_source,omitempty"`
	At         *int64  `json:"balance_at,omitempty"`
	Stale      bool    `json:"stale,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Version    int     `json:"credential_version"`
}

func (s *AgentSession) SaveBalance(ctx context.Context, b AgentBalance) error {
	return s.config.Write(ctx, func(tx *sql.Tx) error {
		return s.update(ctx, tx, "balance_quota=?,balance_usd=?,balance_rate_source=?,balance_at=?", b.Quota, b.USD, b.RateSource, b.At)
	})
}

func (c Config) LastAgentBalance(ctx context.Context, a Account, reason string) (AgentBalance, error) {
	b := AgentBalance{Version: a.Version, Reason: reason}
	err := c.DB.QueryRowContext(ctx, `SELECT k.balance_quota,k.balance_usd,COALESCE(k.balance_rate_source,''),k.balance_at FROM agentrouter_sessions k
 JOIN accounts a ON a.id=k.account_id WHERE a.id=? AND a.credential_version=?`, a.ID, a.Version).Scan(&b.Quota, &b.USD, &b.RateSource, &b.At)
	if errors.Is(err, sql.ErrNoRows) {
		b.Reason = "credential_changed"
		return b, nil
	}
	b.Stale = b.At != nil
	return b, err
}
