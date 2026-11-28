package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"signplex/internal/outbound"
	"signplex/internal/secret"
	"signplex/internal/store"
)

type Proxy struct {
	ID            string `json:"proxy_id"`
	Name          string `json:"name"`
	Revision      int    `json:"revision"`
	Address       string `json:"address"`
	Authenticated bool   `json:"authenticated"`
}

type ProxyInput struct {
	Name     string  `json:"name"`
	URL      *string `json:"url"`
	Revision *int    `json:"revision"`
}

var (
	ErrProxyInUse   = errors.New("代理正在被站点或账号使用，请先更改对应设置")
	ErrProxyChanged = errors.New("代理已被修改，请重新打开后编辑")
	ErrProxyName    = errors.New("代理名称已存在")
)

func Proxies(ctx context.Context, q store.Queryer) ([]Proxy, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,name,revision,address,authenticated FROM proxies ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	proxies := []Proxy{}
	for rows.Next() {
		var p Proxy
		if err := rows.Scan(&p.ID, &p.Name, &p.Revision, &p.Address, &p.Authenticated); err != nil {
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
			return tx.QueryRowContext(ctx, "UPDATE proxies SET name=?,revision=? WHERE id=? RETURNING address,authenticated",
				p.Name, p.Revision, id).Scan(&p.Address, &p.Authenticated)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE proxies SET name=?,revision=?,address=?,authenticated=?,endpoint_box=? WHERE id=?",
			p.Name, p.Revision, p.Address, p.Authenticated, box, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE site_icons SET refresh_at=0 WHERE site_id IN (SELECT id FROM sites WHERE proxy_id=?)", id)
		return err
	})
	return p, err
}

func (c Config) DeleteProxy(ctx context.Context, id string) error {
	return c.Write(ctx, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sites WHERE proxy_id=?)
			OR EXISTS(SELECT 1 FROM accounts WHERE proxy_id=?)`, id, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrProxyInUse
		}
		return tx.QueryRowContext(ctx, "DELETE FROM proxies WHERE id=? RETURNING id", id).Scan(&id)
	})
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
	var revision int
	var box []byte
	if err := c.DB.QueryRowContext(ctx, "SELECT revision,endpoint_box FROM proxies WHERE id=?", id).Scan(&revision, &box); err != nil {
		return outbound.Route{}, err
	}
	raw, err := c.Vault.ProxyURL(id, box)
	if err != nil {
		return outbound.Route{}, err
	}
	u, err := outbound.Parse(raw)
	if err != nil {
		return outbound.Route{}, err
	}
	return outbound.NewRoute(id+"/"+strconv.Itoa(revision), u)
}
