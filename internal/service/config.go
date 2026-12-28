package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/customhttp"
	"signplex/internal/newapi"
	"signplex/internal/schedule"
	"signplex/internal/secret"
	"signplex/internal/store"
	"signplex/internal/sub2api"
	"signplex/internal/update"
)

type Site struct {
	CustomHTTP         *customhttp.Config `json:"custom_http,omitempty"`
	Kind               string             `json:"kind"`
	Sub2API            *sub2api.Config    `json:"sub2api,omitempty"`
	ConfigRevision     int                `json:"config_revision,omitempty"`
	ID                 string             `json:"site_id"`
	Name               string             `json:"name"`
	BaseURL            string             `json:"base_url"`
	Timezone           string             `json:"timezone"`
	Cron               string             `json:"default_cron"`
	RandomDelayMinutes int                `json:"random_delay_minutes"`
	ProxyID            string             `json:"proxy_id"`
	ProxyRevision      int                `json:"-"`
	Enabled            bool               `json:"enabled"`
}
type Account struct {
	CustomCredentialFields []string `json:"custom_credential_fields,omitempty"`
	BalanceRevision        int64    `json:"-"`
	LoginResult            string   `json:"last_login_result,omitempty"`
	SessionStatus          string   `json:"session_status,omitempty"`
	LastLogin              *int64   `json:"last_login_at,omitempty"`
	VerifiedUserID         int64    `json:"verified_user_id,string,omitempty"`
	CredentialUpdated      *int64   `json:"credential_updated_at,omitempty"`
	NeedsCredentials       bool     `json:"needs_credentials,omitempty"`
	HasRefresh             bool     `json:"has_refresh_token,omitempty"`
	ExpiresAt              *int64   `json:"token_expires_at,omitempty"`
	RefreshResult          string   `json:"refresh_result,omitempty"`
	LastRefresh            *int64   `json:"last_refresh_at,omitempty"`
	ID                     string   `json:"account_id"`
	SiteID                 string   `json:"site_id"`
	Name                   string   `json:"name"`
	RemoteUserID           int64    `json:"remote_user_id,string,omitempty"`
	ProxyID                string   `json:"proxy_id"`
	Override               string   `json:"cron_override,omitempty"`
	Enabled                bool     `json:"enabled"`
	Version                int      `json:"credential_version"`
	NextDue                *int64   `json:"next_due_at"`
	nextScheduledAt        *int64
	LastRunAt              *int64 `json:"last_run_at"`
	Box                    []byte `json:"-"`
}
type Config struct {
	*store.Store
	Logger           *slog.Logger
	CleanupWake      Wakeup
	NotificationWake Wakeup
	Version          string
	StartedAt        time.Time
	UpdateChecker    *update.Checker
}

// Wakeup coalesces local work notifications. A nil channel relies on polling.
// Notify must be called after the corresponding database transaction commits.
type Wakeup chan struct{}

func (w Wakeup) Notify() {
	select {
	case w <- struct{}{}:
	default:
	}
}

// InvalidInput is a configuration error suitable for display in a form.
type InvalidInput string

func (e InvalidInput) Error() string { return string(e) }

var ErrSiteHasAccounts = errors.New("站点已绑定账号，无法更改站点类型")

type SiteEdit struct {
	CustomHTTP                *customhttp.Config
	Kind                      *string
	Sub2API                   *sub2api.Config
	Name, URL, Timezone, Cron *string
	ProxyID                   *string
	RandomDelayMinutes        *int
	Enabled                   *bool
	AllowHTTP                 bool
}
type AccountEdit struct {
	Name, Override *string
	ProxyID        *string
	RemoteUserID   *int64
	Enabled        *bool
}

func NormalizeURL(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "#\\") {
		return "", InvalidInput("站点地址无效或含凭据、查询或片段")
	}
	if u.Scheme != "https" && !(allowHTTP && u.Scheme == "http") {
		return "", InvalidInput("请使用 HTTPS，或在站点设置中允许明文 HTTP")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", InvalidInput("站点端口应在 1 到 65535 之间")
		}
		port = strconv.FormatUint(n, 10)
	}
	if port != "" && !(u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80") {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	u.Host = host
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", InvalidInput("部署路径不能包含相对路径段")
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func validName(name string) error {
	if strings.TrimSpace(name) == "" {
		return InvalidInput("名称不能为空")
	}
	return nil
}

func (c Config) AddSite(ctx context.Context, name, raw, zone, expr string, delayMinutes int, allowHTTP bool, proxyID string) (Site, error) {
	return c.CreateSite(ctx, Site{Name: name, BaseURL: raw, Timezone: zone, Cron: expr, RandomDelayMinutes: delayMinutes, ProxyID: proxyID}, allowHTTP)
}

func (c Config) CreateSite(ctx context.Context, s Site, allowHTTP bool) (Site, error) {
	s.ID, s.Name, s.Enabled = secret.ID(), strings.TrimSpace(s.Name), true
	if s.Kind == "" {
		s.Kind = "new-api"
	}
	if err := validName(s.Name); err != nil {
		return s, err
	}
	var err error
	s.BaseURL, err = NormalizeURL(s.BaseURL, allowHTTP)
	if err != nil {
		return s, err
	}
	if _, _, err = nextPlan(s, Account{}, c.Now()); err != nil {
		return s, err
	}
	err = c.Write(ctx, func(tx *sql.Tx) error {
		if e := s.validateKind(); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO sites(id,name,base_url,timezone,default_cron,random_delay_minutes,proxy_id,kind) VALUES (?,?,?,?,?,?,NULLIF(?,''),?)", s.ID, s.Name, s.BaseURL, s.Timezone, s.Cron, s.RandomDelayMinutes, s.ProxyID, s.Kind); e != nil {
			return e
		}
		return s.saveRules(ctx, tx)
	})
	return s, err
}

const siteSelect = `SELECT id,name,base_url,timezone,default_cron,random_delay_minutes,enabled,COALESCE(proxy_id,''),
	COALESCE((SELECT revision FROM proxies WHERE id=sites.proxy_id),0),kind,COALESCE(c.config,h.config),COALESCE(c.revision,h.revision,0)
	FROM sites LEFT JOIN sub2api_checkin_configs c ON c.site_id=sites.id
	LEFT JOIN custom_http_checkin_configs h ON h.site_id=sites.id`

type scanner interface{ Scan(...any) error }

func scanSite(r scanner) (s Site, err error) {
	var rules []byte
	err = r.Scan(&s.ID, &s.Name, &s.BaseURL, &s.Timezone, &s.Cron, &s.RandomDelayMinutes, &s.Enabled, &s.ProxyID, &s.ProxyRevision, &s.Kind, &rules, &s.ConfigRevision)
	if err == nil && s.Kind == sub2api.Kind {
		err = json.Unmarshal(rules, &s.Sub2API)
	} else if err == nil && s.Kind == customhttp.Kind {
		err = json.Unmarshal(rules, &s.CustomHTTP)
	}
	return
}
func SiteByID(ctx context.Context, q store.Queryer, id string) (Site, error) {
	return scanSite(q.QueryRowContext(ctx, siteSelect+" WHERE id=?", id))
}
func Sites(ctx context.Context, q store.Queryer) ([]Site, error) {
	rows, err := q.QueryContext(ctx, siteSelect+" ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		s, e := scanSite(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

const accountSelect = `SELECT id,site_id,name,COALESCE(remote_user_id,0),COALESCE(cron_override,''),enabled,credential_version,balance_revision,next_scheduled_at,next_due_at,last_run_at,token_box,COALESCE(proxy_id,''),
	s.refresh_box IS NOT NULL,s.expires_at_ms,COALESCE(s.refresh_result,''),s.last_refresh_ms,COALESCE(s.needs_credentials,k.needs_credentials,g.needs_credentials,0),
	COALESCE(k.verified_user_id,g.verified_user_id,0),k.updated_at,COALESCE(k.reason,g.reason,''),g.last_login_at,COALESCE(g.last_login_result,''),custom_credential_fields FROM accounts LEFT JOIN sub2api_sessions s ON s.account_id=accounts.id
	LEFT JOIN anyrouter_sessions k ON k.account_id=accounts.id LEFT JOIN agentrouter_sessions g ON g.account_id=accounts.id`

func scanAccount(r scanner) (a Account, err error) {
	var fields []byte
	err = r.Scan(&a.ID, &a.SiteID, &a.Name, &a.RemoteUserID, &a.Override, &a.Enabled, &a.Version, &a.BalanceRevision, &a.nextScheduledAt, &a.NextDue, &a.LastRunAt, &a.Box, &a.ProxyID, &a.HasRefresh, &a.ExpiresAt, &a.RefreshResult, &a.LastRefresh, &a.NeedsCredentials, &a.VerifiedUserID, &a.CredentialUpdated, &a.SessionStatus, &a.LastLogin, &a.LoginResult, &fields)
	if err == nil && fields != nil {
		err = json.Unmarshal(fields, &a.CustomCredentialFields)
	}
	return
}
func AccountByID(ctx context.Context, q store.Queryer, id string) (Account, error) {
	return scanAccount(q.QueryRowContext(ctx, accountSelect+" WHERE id=?", id))
}
func AccountInSite(ctx context.Context, q store.Queryer, siteID, accountID string) (Account, error) {
	return scanAccount(q.QueryRowContext(ctx, accountSelect+" WHERE site_id=? AND id=?", siteID, accountID))
}
func Accounts(ctx context.Context, q store.Queryer, siteID string) ([]Account, error) {
	rows, err := q.QueryContext(ctx, accountSelect+" WHERE site_id=? ORDER BY name,id", siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, e := scanAccount(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func AccountsBySite(ctx context.Context, q store.Queryer) (map[string][]Account, error) {
	rows, err := q.QueryContext(ctx, accountSelect+" ORDER BY site_id,name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make(map[string][]Account)
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		groups[a.SiteID] = append(groups[a.SiteID], a)
	}
	return groups, rows.Err()
}

func Plan(s Site, a Account) (schedule.Plan, error) {
	expr := a.Override
	if expr == "" {
		expr = s.Cron
	}
	return schedule.Parse(expr, s.Timezone, s.RandomDelayMinutes)
}

// PreviewSchedule uses the same validation as a save without drawing an account's delay.
func (c Config) PreviewSchedule(expr, zone string, delayMinutes int) (int64, error) {
	s := Site{Cron: expr, Timezone: zone, RandomDelayMinutes: delayMinutes}
	_, base, err := nextPlan(s, Account{}, c.Now())
	return base, err
}

func nextPlan(s Site, a Account, now time.Time) (schedule.Plan, int64, error) {
	p, err := Plan(s, a)
	var base int64
	if err == nil {
		base, err = p.NextUnix(now)
	}
	if err != nil {
		err = InvalidInput(err.Error())
	}
	return p, base, err
}

func (a *Account) reschedule(s Site, now time.Time, keepBase bool) error {
	p, base, err := nextPlan(s, *a, now)
	if err != nil {
		return err
	}
	if !s.Enabled || !a.Enabled {
		a.nextScheduledAt, a.NextDue = nil, nil
		return nil
	}
	if keepBase && a.nextScheduledAt != nil {
		base = *a.nextScheduledAt
	}
	due := p.DelayedUnix(base)
	a.nextScheduledAt, a.NextDue = &base, &due
	return nil
}
func (c Config) EditSite(ctx context.Context, id string, e SiteEdit) (s Site, err error) {
	err = c.Write(ctx, func(tx *sql.Tx) error {
		var x error
		s, x = SiteByID(ctx, tx, id)
		if x != nil {
			return x
		}
		old := s
		if e.Name != nil {
			s.Name = strings.TrimSpace(*e.Name)
			if x = validName(s.Name); x != nil {
				return x
			}
		}
		if e.URL != nil {
			s.BaseURL, x = NormalizeURL(*e.URL, e.AllowHTTP)
			if x != nil {
				return x
			}
		}
		if e.Kind != nil {
			s.Kind = *e.Kind
		}
		if old.Kind != s.Kind {
			var exists bool
			if x = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE site_id=?)", id).Scan(&exists); x != nil {
				return x
			}
			if exists {
				return ErrSiteHasAccounts
			}
			s.Sub2API = nil
			s.CustomHTTP = nil
		}
		if e.Sub2API != nil {
			s.Sub2API = e.Sub2API
		}
		if e.CustomHTTP != nil {
			s.CustomHTTP = e.CustomHTTP
		}
		if e.Sub2API != nil || e.CustomHTTP != nil || old.Kind != s.Kind {
			if x = s.validateKind(); x != nil {
				return x
			}
			if x = s.saveRules(ctx, tx); x != nil {
				return x
			}
		}
		if e.Timezone != nil {
			s.Timezone = *e.Timezone
		}
		if e.Cron != nil {
			s.Cron = *e.Cron
		}
		if e.RandomDelayMinutes != nil {
			s.RandomDelayMinutes = *e.RandomDelayMinutes
		}
		if e.ProxyID != nil {
			s.ProxyID = *e.ProxyID
		}
		if e.Enabled != nil {
			s.Enabled = *e.Enabled
		}
		now := c.Now()
		if _, _, x = nextPlan(s, Account{}, now); x != nil {
			return x
		}
		if _, x = tx.ExecContext(ctx, "UPDATE sites SET name=?,base_url=?,timezone=?,default_cron=?,random_delay_minutes=?,enabled=?,proxy_id=NULLIF(?,''),kind=? WHERE id=?", s.Name, s.BaseURL, s.Timezone, s.Cron, s.RandomDelayMinutes, s.Enabled, s.ProxyID, s.Kind, id); x != nil {
			return x
		}
		if s.BaseURL != old.BaseURL {
			if x = s.invalidateAddressState(ctx, tx); x != nil {
				return x
			}
		}
		if s.ProxyID != old.ProxyID || s.Kind != old.Kind {
			if _, x = tx.ExecContext(ctx, "UPDATE site_icons SET refresh_at=0 WHERE site_id=?", id); x != nil {
				return x
			}
		}
		as, x := Accounts(ctx, tx, id)
		if x != nil {
			return x
		}
		for _, a := range as {
			sameBase := s.Enabled == old.Enabled && s.Timezone == old.Timezone && (s.Cron == old.Cron || a.Override != "")
			if sameBase && s.RandomDelayMinutes == old.RandomDelayMinutes {
				continue
			}
			if x = a.reschedule(s, now, sameBase); x != nil {
				return x
			}
			if _, x = tx.ExecContext(ctx, "UPDATE accounts SET next_scheduled_at=?,next_due_at=? WHERE id=?", a.nextScheduledAt, a.NextDue, a.ID); x != nil {
				return x
			}
		}
		return nil
	})
	return
}

// Keep the last balance, but ignore late reads from the previous address.
func (s Site) invalidateAddressState(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "UPDATE accounts SET balance_revision=balance_revision+1 WHERE site_id=?", s.ID); err != nil {
		return err
	}
	const accounts = ` WHERE account_id IN (SELECT id FROM accounts WHERE site_id=?)`
	var err error
	switch s.Kind {
	case agentrouter.Kind:
		// A login cookie or bearer belongs to one deployment. Keep the password and identity binding.
		_, err = tx.ExecContext(ctx, `UPDATE agentrouter_sessions SET session_box=NULL,session_updated_at=NULL,
 owner=NULL,lease_until=NULL,revision=revision+1,reason=CASE WHEN needs_credentials THEN reason
 WHEN last_login_at IS NULL THEN 'session_missing' ELSE 'session_unavailable_after_login' END`+accounts, s.ID)
	case anyrouter.Kind:
		_, err = tx.ExecContext(ctx, `UPDATE anyrouter_sessions SET owner=NULL,lease_until=NULL,revision=revision+1,
 reason=CASE WHEN needs_credentials THEN reason ELSE 'unverified' END`+accounts, s.ID)
	case sub2api.Kind:
		// A late profile or refresh response must not confirm identity for the new address.
		_, err = tx.ExecContext(ctx, `UPDATE sub2api_sessions SET revision=revision+1,refresh_owner=NULL,
 lease_until_ms=NULL,check_identity=(user_id IS NOT NULL)`+accounts, s.ID)
	}
	return err
}

func tokenOK(token string) error {
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return InvalidInput("访问令牌为空或含无效字符")
	}
	return nil
}
func (c Config) CreateAccount(ctx context.Context, siteID, name, override string, remoteUserID int64, proxyID string, input AccountTokens) (a Account, err error) {
	if input.RemoteUserID != nil {
		return a, InvalidInput("创建账号时请使用账号的站点用户 ID 字段")
	}
	a = Account{ID: secret.ID(), SiteID: siteID, Name: strings.TrimSpace(name), RemoteUserID: remoteUserID, ProxyID: proxyID, Override: override, Enabled: true, Version: 1}
	if remoteUserID < 0 {
		return a, InvalidInput("站点用户 ID 必须是正整数")
	}
	if err = validName(a.Name); err != nil {
		return
	}
	err = c.Write(ctx, func(tx *sql.Tx) error {
		s, x := SiteByID(ctx, tx, siteID)
		if x != nil {
			return x
		}
		if x = a.reschedule(s, c.Now(), false); x != nil {
			return x
		}
		box, fingerprint, x := c.sealCredentials(s, &a, input)
		if x != nil {
			return x
		}
		if s.Kind == agentrouter.Kind && remoteUserID != 0 {
			return InvalidInput("AgentRouter 自动核实站点用户 ID")
		}
		if s.Kind == sub2api.Kind && remoteUserID != 0 {
			return InvalidInput("Sub2API 账号使用面板会话")
		}
		if s.Kind == customhttp.Kind && remoteUserID != 0 {
			return InvalidInput("请通过自定义凭据字段配置站点用户 ID")
		}
		_, x = tx.ExecContext(ctx, "INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,remote_user_id,cron_override,next_scheduled_at,next_due_at,proxy_id) VALUES (?,?,?,?,?,NULLIF(?,0),NULLIF(?,''),?,?,NULLIF(?,''))", a.ID, siteID, a.Name, box, fingerprint, a.RemoteUserID, override, a.nextScheduledAt, a.NextDue, proxyID)
		if x == nil && s.Kind == agentrouter.Kind {
			a.SessionStatus = "session_missing"
			return resetAgentSession(ctx, tx, a.ID)
		}
		if x == nil && s.Kind == customhttp.Kind {
			return saveCustomCredentialFields(ctx, tx, &a, input.CustomCredentials)
		}
		if x == nil && s.Kind == anyrouter.Kind {
			return c.importAnyRouterSession(ctx, tx, &a)
		}
		if x != nil || s.Kind != sub2api.Kind {
			return x
		}
		a.HasRefresh, a.ExpiresAt = input.Refresh != "", input.ExpiresAt
		return c.importSession(ctx, tx, a, input)
	})
	return
}
func (c Config) SetCredentials(ctx context.Context, id string, input AccountTokens) error {
	return c.Write(ctx, func(tx *sql.Tx) error {
		a, err := AccountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		s, err := SiteByID(ctx, tx, a.SiteID)
		if err != nil {
			return err
		}
		if input.RemoteUserID != nil {
			if s.Kind != anyrouter.Kind || *input.RemoteUserID <= 0 {
				return InvalidInput("更换凭据时仅 AnyRouter 可指定正整数站点用户 ID")
			}
			if a.VerifiedUserID > 0 && a.VerifiedUserID != *input.RemoteUserID {
				return InvalidInput("此账号已绑定其他站点用户 ID")
			}
			a.RemoteUserID = *input.RemoteUserID
		}
		box, fingerprint, err := c.sealCredentials(s, &a, input)
		if err != nil {
			return err
		}
		if s.Kind == sub2api.Kind {
			if err = c.importSession(ctx, tx, a, input); err != nil {
				return err
			}
		} else if s.Kind == agentrouter.Kind {
			if err = resetAgentSession(ctx, tx, a.ID); err != nil {
				return err
			}
		} else if s.Kind == anyrouter.Kind {
			if err = c.importAnyRouterSession(ctx, tx, &a); err != nil {
				return err
			}
		}
		if s.Kind == customhttp.Kind {
			if err = saveCustomCredentialFields(ctx, tx, &a, input.CustomCredentials); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "UPDATE accounts SET token_box=?,token_fingerprint=?,remote_user_id=NULLIF(?,0),credential_version=credential_version+1 WHERE id=?", box, fingerprint, a.RemoteUserID, id)
		return err
	})
}
func (c Config) EditAccount(ctx context.Context, id string, e AccountEdit) (a Account, err error) {
	err = c.Write(ctx, func(tx *sql.Tx) error {
		var x error
		a, x = AccountByID(ctx, tx, id)
		if x != nil {
			return x
		}
		oldEnabled, oldOverride := a.Enabled, a.Override
		s, x := SiteByID(ctx, tx, a.SiteID)
		if x != nil {
			return x
		}
		if e.Name != nil {
			a.Name = strings.TrimSpace(*e.Name)
			if x = validName(a.Name); x != nil {
				return x
			}
		}
		if e.Override != nil {
			a.Override = *e.Override
		}
		if e.ProxyID != nil {
			a.ProxyID = *e.ProxyID
		}
		if s.Kind == agentrouter.Kind && e.RemoteUserID != nil {
			return InvalidInput("AgentRouter 自动核实站点用户 ID")
		}
		if s.Kind == customhttp.Kind && e.RemoteUserID != nil {
			return InvalidInput("请通过自定义凭据字段配置站点用户 ID")
		}
		if s.Kind == anyrouter.Kind && e.RemoteUserID != nil && *e.RemoteUserID <= 0 {
			return InvalidInput("AnyRouter 账号必须填写站点用户 ID（New-Api-User）")
		}
		if e.RemoteUserID != nil && *e.RemoteUserID != a.RemoteUserID {
			if s.Kind == sub2api.Kind {
				return InvalidInput("Sub2API 账号使用面板会话")
			}
			if *e.RemoteUserID < 0 {
				return InvalidInput("站点用户 ID 必须是正整数")
			}
			if s.Kind == anyrouter.Kind {
				if a.VerifiedUserID != 0 && *e.RemoteUserID != 0 && a.VerifiedUserID != *e.RemoteUserID {
					return InvalidInput("此账号已绑定其他站点用户 ID")
				}
				if _, x = tx.ExecContext(ctx, "UPDATE anyrouter_sessions SET owner=NULL,lease_until=NULL WHERE account_id=?", id); x != nil {
					return x
				}
			}
			a.RemoteUserID = *e.RemoteUserID
			a.Version++
		}
		if e.Enabled != nil {
			a.Enabled = *e.Enabled
		}
		if oldEnabled != a.Enabled || oldOverride != a.Override {
			if x = a.reschedule(s, c.Now(), false); x != nil {
				return x
			}
		}
		_, x = tx.ExecContext(ctx, "UPDATE accounts SET name=?,remote_user_id=NULLIF(?,0),credential_version=?,cron_override=NULLIF(?,''),enabled=?,next_scheduled_at=?,next_due_at=?,proxy_id=NULLIF(?,'') WHERE id=?", a.Name, a.RemoteUserID, a.Version, a.Override, a.Enabled, a.nextScheduledAt, a.NextDue, a.ProxyID, id)
		if x == nil && (e.ProxyID != nil || e.RemoteUserID != nil) {
			a, x = AccountByID(ctx, tx, id)
		}
		return x
	})
	return
}
func (c Config) Credential(a Account) (newapi.Credentials, error) {
	token, err := c.Vault.Token(a.SiteID, a.ID, a.Box)
	if err != nil {
		return newapi.Credentials{}, err
	}
	return newapi.Credentials{Token: token, UserID: a.RemoteUserID}, nil
}
func (c Config) GetSite(ctx context.Context, id string) (Site, error) {
	s, err := SiteByID(ctx, c.Reader(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("站点 %s 不存在", id)
	}
	return s, err
}
