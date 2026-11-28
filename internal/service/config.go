package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/schedule"
	"signplex/internal/secret"
	"signplex/internal/store"
)

type Site struct {
	ID                 string `json:"site_id"`
	Name               string `json:"name"`
	BaseURL            string `json:"base_url"`
	Timezone           string `json:"timezone"`
	Cron               string `json:"default_cron"`
	RandomDelayMinutes int    `json:"random_delay_minutes"`
	ProxyID            string `json:"proxy_id"`
	ProxyRevision      int    `json:"-"`
	Enabled            bool   `json:"enabled"`
}
type Account struct {
	ID              string `json:"account_id"`
	SiteID          string `json:"site_id"`
	Name            string `json:"name"`
	RemoteUserID    int64  `json:"remote_user_id,string,omitempty"`
	ProxyID         string `json:"proxy_id"`
	Override        string `json:"cron_override,omitempty"`
	Enabled         bool   `json:"enabled"`
	Version         int    `json:"credential_version"`
	NextDue         *int64 `json:"next_due_at"`
	nextScheduledAt *int64
	LastRunAt       *int64 `json:"last_run_at"`
	Box             []byte `json:"-"`
}
type Config struct{ *store.Store }

// InvalidInput is a configuration error suitable for display in a form.
type InvalidInput string

func (e InvalidInput) Error() string { return string(e) }

var ErrSiteHasAccounts = errors.New("已绑定账号，迁移地址请建立新站点")

type SiteEdit struct {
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
	s := Site{ID: secret.ID(), Name: strings.TrimSpace(name), Timezone: zone, Cron: expr, RandomDelayMinutes: delayMinutes, Enabled: true, ProxyID: proxyID}
	if err := validName(s.Name); err != nil {
		return s, err
	}
	var err error
	s.BaseURL, err = NormalizeURL(raw, allowHTTP)
	if err != nil {
		return s, err
	}
	if _, _, err = nextPlan(s, Account{}, c.Now()); err != nil {
		return s, err
	}
	_, err = c.DB.ExecContext(ctx, "INSERT INTO sites(id,name,base_url,timezone,default_cron,random_delay_minutes,proxy_id) VALUES (?,?,?,?,?,?,NULLIF(?,''))", s.ID, s.Name, s.BaseURL, zone, expr, delayMinutes, proxyID)
	return s, err
}

const siteSelect = `SELECT id,name,base_url,timezone,default_cron,random_delay_minutes,enabled,COALESCE(proxy_id,''),
	COALESCE((SELECT revision FROM proxies WHERE id=sites.proxy_id),0) FROM sites`

type scanner interface{ Scan(...any) error }

func scanSite(r scanner) (s Site, err error) {
	err = r.Scan(&s.ID, &s.Name, &s.BaseURL, &s.Timezone, &s.Cron, &s.RandomDelayMinutes, &s.Enabled, &s.ProxyID, &s.ProxyRevision)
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

const accountSelect = "SELECT id,site_id,name,COALESCE(remote_user_id,0),COALESCE(cron_override,''),enabled,credential_version,next_scheduled_at,next_due_at,last_run_at,token_box,COALESCE(proxy_id,'') FROM accounts"

func scanAccount(r scanner) (a Account, err error) {
	err = r.Scan(&a.ID, &a.SiteID, &a.Name, &a.RemoteUserID, &a.Override, &a.Enabled, &a.Version, &a.nextScheduledAt, &a.NextDue, &a.LastRunAt, &a.Box, &a.ProxyID)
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

func Plan(s Site, a Account) (schedule.Plan, error) {
	expr := a.Override
	if expr == "" {
		expr = s.Cron
	}
	return schedule.Parse(expr, s.Timezone, s.RandomDelayMinutes)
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
			if old.BaseURL != s.BaseURL {
				var exists bool
				if x = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE site_id=?)", id).Scan(&exists); x != nil {
					return x
				}
				if exists {
					return ErrSiteHasAccounts
				}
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
		if _, x = tx.ExecContext(ctx, "UPDATE sites SET name=?,base_url=?,timezone=?,default_cron=?,random_delay_minutes=?,enabled=?,proxy_id=NULLIF(?,'') WHERE id=?", s.Name, s.BaseURL, s.Timezone, s.Cron, s.RandomDelayMinutes, s.Enabled, s.ProxyID, id); x != nil {
			return x
		}
		if s.ProxyID != old.ProxyID {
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

func tokenOK(token string) error {
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return InvalidInput("访问令牌为空或含无效字符")
	}
	return nil
}
func (c Config) AddAccount(ctx context.Context, siteID, name, token, override string, remoteUserID int64, proxyID string) (a Account, err error) {
	a = Account{ID: secret.ID(), SiteID: siteID, Name: strings.TrimSpace(name), RemoteUserID: remoteUserID, ProxyID: proxyID, Override: override, Enabled: true, Version: 1}
	if remoteUserID < 0 {
		return a, InvalidInput("站点用户 ID 必须是正整数")
	}
	if err = validName(a.Name); err != nil {
		return
	}
	if err = tokenOK(token); err != nil {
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
		_, x = tx.ExecContext(ctx, "INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,remote_user_id,cron_override,next_scheduled_at,next_due_at,proxy_id) VALUES (?,?,?,?,?,NULLIF(?,0),NULLIF(?,''),?,?,NULLIF(?,''))", a.ID, siteID, a.Name, c.Vault.Seal(siteID, a.ID, token), c.Vault.Fingerprint(siteID, token), a.RemoteUserID, override, a.nextScheduledAt, a.NextDue, proxyID)
		return x
	})
	return
}
func (c Config) Rotate(ctx context.Context, id, token string) error {
	if err := tokenOK(token); err != nil {
		return err
	}
	return c.Write(ctx, func(tx *sql.Tx) error {
		a, err := AccountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE accounts SET token_box=?,token_fingerprint=?,credential_version=credential_version+1 WHERE id=?", c.Vault.Seal(a.SiteID, id, token), c.Vault.Fingerprint(a.SiteID, token), id)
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
		if e.RemoteUserID != nil && *e.RemoteUserID != a.RemoteUserID {
			if *e.RemoteUserID < 0 {
				return InvalidInput("站点用户 ID 必须是正整数")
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
	s, err := SiteByID(ctx, c.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("站点 %s 不存在", id)
	}
	return s, err
}
