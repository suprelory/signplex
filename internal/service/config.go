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

	"signplex/internal/schedule"
	"signplex/internal/secret"
	"signplex/internal/store"
)

type Site struct {
	ID       string `json:"site_id"`
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`
	Timezone string `json:"timezone"`
	Cron     string `json:"default_cron"`
	Enabled  bool   `json:"enabled"`
}
type Account struct {
	ID       string `json:"account_id"`
	SiteID   string `json:"site_id"`
	Name     string `json:"name"`
	Override string `json:"cron_override,omitempty"`
	Enabled  bool   `json:"enabled"`
	Version  int    `json:"credential_version"`
	NextDue  *int64 `json:"next_due_at"`
	Box      []byte `json:"-"`
}
type Config struct{ *store.Store }

// InvalidInput is a configuration error suitable for display in a form.
type InvalidInput string

func (e InvalidInput) Error() string { return string(e) }

var ErrSiteHasAccounts = errors.New("已绑定账号，迁移地址请建立新站点")

type SiteEdit struct {
	Name, URL, Timezone, Cron *string
	Enabled                   *bool
	AllowHTTP                 bool
}
type AccountEdit struct {
	Name, Override *string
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

func (c Config) AddSite(ctx context.Context, name, raw, zone, expr string, allowHTTP bool) (Site, error) {
	s := Site{ID: secret.ID(), Name: strings.TrimSpace(name), Timezone: zone, Cron: expr, Enabled: true}
	if err := validName(s.Name); err != nil {
		return s, err
	}
	var err error
	s.BaseURL, err = NormalizeURL(raw, allowHTTP)
	if err != nil {
		return s, err
	}
	if _, err = due(s, Account{Enabled: true}, c.Now()); err != nil {
		return s, err
	}
	_, err = c.DB.ExecContext(ctx, "INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES (?,?,?,?,?)", s.ID, s.Name, s.BaseURL, zone, expr)
	return s, err
}

const siteSelect = "SELECT id,name,base_url,timezone,default_cron,enabled FROM sites"

type scanner interface{ Scan(...any) error }

func scanSite(r scanner) (s Site, err error) {
	err = r.Scan(&s.ID, &s.Name, &s.BaseURL, &s.Timezone, &s.Cron, &s.Enabled)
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

const accountSelect = "SELECT id,site_id,name,COALESCE(cron_override,''),enabled,credential_version,next_due_at,token_box FROM accounts"

func scanAccount(r scanner) (a Account, err error) {
	err = r.Scan(&a.ID, &a.SiteID, &a.Name, &a.Override, &a.Enabled, &a.Version, &a.NextDue, &a.Box)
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
	return schedule.Parse(expr, s.Timezone)
}

func due(s Site, a Account, now time.Time) (*int64, error) {
	p, err := Plan(s, a)
	if err != nil {
		return nil, InvalidInput(err.Error())
	}
	n, err := p.NextUnix(now)
	if err != nil {
		return nil, InvalidInput(err.Error())
	}
	if !s.Enabled || !a.Enabled {
		return nil, nil
	}
	return &n, nil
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
		if e.Enabled != nil {
			s.Enabled = *e.Enabled
		}
		now := c.Now()
		if _, x = due(s, Account{Enabled: true}, now); x != nil {
			return x
		}
		if _, x = tx.ExecContext(ctx, "UPDATE sites SET name=?,base_url=?,timezone=?,default_cron=?,enabled=? WHERE id=?", s.Name, s.BaseURL, s.Timezone, s.Cron, s.Enabled, id); x != nil {
			return x
		}
		as, x := Accounts(ctx, tx, id)
		if x != nil {
			return x
		}
		for _, a := range as {
			if s.Enabled == old.Enabled && s.Timezone == old.Timezone && (s.Cron == old.Cron || a.Override != "") {
				continue
			}
			n, x := due(s, a, now)
			if x != nil {
				return x
			}
			if _, x = tx.ExecContext(ctx, "UPDATE accounts SET next_due_at=? WHERE id=?", n, a.ID); x != nil {
				return x
			}
		}
		return nil
	})
	return
}

func tokenOK(token string) error {
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return InvalidInput("PAT 为空或含无效字符")
	}
	return nil
}
func (c Config) AddAccount(ctx context.Context, siteID, name, token, override string) (a Account, err error) {
	a = Account{ID: secret.ID(), SiteID: siteID, Name: strings.TrimSpace(name), Override: override, Enabled: true, Version: 1}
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
		a.NextDue, x = due(s, a, c.Now())
		if x != nil {
			return x
		}
		_, x = tx.ExecContext(ctx, "INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,cron_override,next_due_at) VALUES (?,?,?,?,?,NULLIF(?,''),?)", a.ID, siteID, a.Name, c.Vault.Seal(siteID, a.ID, token), c.Vault.Fingerprint(siteID, token), override, a.NextDue)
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
		if e.Enabled != nil {
			a.Enabled = *e.Enabled
		}
		if oldEnabled != a.Enabled || oldOverride != a.Override {
			a.NextDue, x = due(s, a, c.Now())
			if x != nil {
				return x
			}
		}
		_, x = tx.ExecContext(ctx, "UPDATE accounts SET name=?,cron_override=NULLIF(?,''),enabled=?,next_due_at=? WHERE id=?", a.Name, a.Override, a.Enabled, a.NextDue, id)
		return x
	})
	return
}
func (c Config) Credential(a Account) (string, error) { return c.Vault.Token(a.SiteID, a.ID, a.Box) }
func (c Config) GetSite(ctx context.Context, id string) (Site, error) {
	s, err := SiteByID(ctx, c.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("站点 %s 不存在", id)
	}
	return s, err
}
