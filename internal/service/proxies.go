package service

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/store"
)

type Proxy struct {
	ID                   string         `json:"proxy_id"`
	Name                 string         `json:"name"`
	Revision             int            `json:"revision"`
	Address              string         `json:"address"`
	Authenticated        bool           `json:"authenticated"`
	NotificationChannels int            `json:"notification_channels"`
	Location             *ProxyLocation `json:"location"`
}

type ProxyInput struct {
	Name     string  `json:"name"`
	URL      *string `json:"url"`
	Revision *int    `json:"revision"`
}

var (
	ErrProxyInUse   = errors.New("代理正在被站点、账号或通知渠道使用，请先更改对应设置")
	ErrProxyChanged = errors.New("代理已被修改，请重新打开后编辑")
	ErrProxyName    = errors.New("代理名称已存在")
)

const proxySelect = `SELECT p.id,p.name,p.revision,p.address,p.authenticated,l.proxy_id IS NOT NULL,
	COALESCE(l.exit_ip,''),COALESCE(l.country_code,''),COALESCE(l.region,''),COALESCE(l.city,''),COALESCE(l.source,''),
	COALESCE(l.observed_at,0),COALESCE(l.attempted_at,0),COALESCE(l.refresh_at,0),COALESCE(l.error_code,''),
	(SELECT COUNT(*) FROM notification_channels WHERE proxy_id=p.id AND deleted_at IS NULL)
	FROM proxies p LEFT JOIN proxy_locations l ON l.proxy_id=p.id AND l.revision=p.revision`

func scanProxy(row scanner) (Proxy, error) {
	var p Proxy
	var l ProxyLocation
	var located bool
	err := row.Scan(&p.ID, &p.Name, &p.Revision, &p.Address, &p.Authenticated, &located,
		&l.ExitIP, &l.CountryCode, &l.Region, &l.City, &l.Source, &l.ObservedAt, &l.AttemptedAt, &l.RefreshAt, &l.ErrorCode, &p.NotificationChannels)
	if located {
		p.Location = &l
	}
	return p, err
}

func proxyByID(ctx context.Context, q store.Queryer, id string) (Proxy, error) {
	return scanProxy(q.QueryRowContext(ctx, proxySelect+" WHERE p.id=?", id))
}

func Proxies(ctx context.Context, q store.Queryer) ([]Proxy, error) {
	rows, err := q.QueryContext(ctx, proxySelect+" ORDER BY p.name,p.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	proxies := []Proxy{}
	for rows.Next() {
		p, err := scanProxy(rows)
		if err != nil {
			return nil, err
		}
		proxies = append(proxies, p)
	}
	return proxies, rows.Err()
}

func (c Config) SaveProxy(ctx context.Context, id string, input ProxyInput) (Proxy, error) {
	p := Proxy{ID: id, Name: strings.TrimSpace(input.Name)}
	if err := validName(p.Name); err != nil {
		return p, err
	}
	if id == "" {
		if input.URL == nil {
			return p, InvalidInput("请输入代理地址")
		}
		p.ID = secret.ID()
	}
	var box []byte
	if input.URL != nil {
		u, err := outbound.Parse(*input.URL)
		if err != nil {
			return p, InvalidInput(err.Error())
		}
		box = c.Vault.SealProxy(p.ID, u.String())
		p.Authenticated = u.User != nil
		u.User = nil
		p.Address = u.String()
	}
	err := c.Write(ctx, func(tx *sql.Tx) error {
		var duplicate bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM proxies WHERE name=? AND id<>?)", p.Name, id).Scan(&duplicate); err != nil {
			return err
		}
		if duplicate {
			return ErrProxyName
		}
		if id == "" {
			p.Revision = 1
			_, err := tx.ExecContext(ctx, "INSERT INTO proxies(id,name,address,authenticated,endpoint_box) VALUES (?,?,?,?,?)",
				p.ID, p.Name, p.Address, p.Authenticated, box)
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM proxies WHERE id=?", id).Scan(&p.Revision); err != nil {
			return err
		}
		if input.Revision != nil && *input.Revision != p.Revision {
			return ErrProxyChanged
		}
		p.Revision++
		if input.URL == nil {
			if _, err := tx.ExecContext(ctx, "UPDATE proxies SET name=?,revision=? WHERE id=?", p.Name, p.Revision, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE proxy_locations SET revision=?,probe_id='' WHERE proxy_id=?", p.Revision, id); err != nil {
				return err
			}
			var err error
			p, err = proxyByID(ctx, tx, id)
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE proxies SET name=?,revision=?,address=?,authenticated=?,endpoint_box=? WHERE id=?",
			p.Name, p.Revision, p.Address, p.Authenticated, box, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM proxy_locations WHERE proxy_id=?", id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE site_icons SET refresh_at=0 WHERE site_id IN (SELECT id FROM sites WHERE proxy_id=?)", id)
		return err
	})
	if err == nil && id != "" {
		c.ProxyRoutes.Invalidate(id, p.Revision)
	}
	return p, err
}

func (c Config) DeleteProxy(ctx context.Context, id string) error {
	err := c.Write(ctx, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sites WHERE proxy_id=?)
			OR EXISTS(SELECT 1 FROM accounts WHERE proxy_id=?)
			OR EXISTS(SELECT 1 FROM notification_channels WHERE proxy_id=? AND deleted_at IS NULL)`, id, id, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrProxyInUse
		}
		return tx.QueryRowContext(ctx, "DELETE FROM proxies WHERE id=? RETURNING id", id).Scan(&id)
	})
	if err == nil {
		c.ProxyRoutes.Invalidate(id, 0)
	}
	return err
}

func (a Account) EffectiveProxyID(s Site) string {
	if a.ProxyID != "" {
		return a.ProxyID
	}
	return s.ProxyID
}

func (c Config) ProxyRoute(ctx context.Context, id string) (outbound.Route, error) {
	if id == "" {
		return outbound.Route{}, nil
	}
	return c.savedProxyRoute(ctx, id, 0)
}

func (c Config) savedProxyRoute(ctx context.Context, id string, expectedRevision int) (outbound.Route, error) {
	return c.ProxyRoutes.Acquire(id, func() (int, *url.URL, error) {
		var revision int
		var box []byte
		if err := c.Reader().QueryRowContext(ctx, "SELECT revision,endpoint_box FROM proxies WHERE id=?", id).Scan(&revision, &box); err != nil {
			return 0, nil, err
		}
		if expectedRevision != 0 && revision != expectedRevision {
			return 0, nil, ErrProxyChanged
		}
		raw, err := c.Vault.ProxyURL(id, box)
		if err != nil {
			return 0, nil, err
		}
		u, err := outbound.Parse(raw)
		return revision, u, err
	})
}
