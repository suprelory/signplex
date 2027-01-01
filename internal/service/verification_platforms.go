package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"signplex/internal/secret"
	"signplex/internal/verification"
)

var (
	ErrPlatformDisabled = errors.New("请先启用该验证平台并保存设置")
	ErrPlatformChanged  = errors.New("平台配置或测试结果已更新，请查看最新结果")
)

const verificationKeyScope = "verification-platform"

// VerificationCredential loads credentials for a single enabled instance.
func (c Config) VerificationCredential(ctx context.Context, provider string) (p verification.Platform, revision int64, err error) {
	var box, raw []byte
	err = c.DB.QueryRowContext(ctx, "SELECT name,api_key_box,base_url,config,revision FROM verification_platforms WHERE provider=? AND enabled=1", provider).Scan(&p.Name, &box, &p.BaseURL, &raw, &revision)
	if err != nil {
		return
	}
	if err = json.Unmarshal(raw, &p.Config); err != nil {
		return
	}
	if p.Config.NeedsKey() {
		p.Key, err = c.Vault.Token(verificationKeyScope, provider, box)
	}
	return
}

type VerificationPlatform struct {
	Provider      string              `json:"provider"`
	Name          string              `json:"name"`
	Enabled       bool                `json:"enabled"`
	HasAPIKey     bool                `json:"has_api_key"`
	BaseURL       string              `json:"base_url"`
	Config        verification.Config `json:"config"`
	Revision      int64               `json:"revision"`
	Balance       *string             `json:"balance"`
	ObservedAt    *int64              `json:"observed_at,omitempty"`
	TestedAt      *int64              `json:"tested_at,omitempty"`
	LastResult    string              `json:"last_result,omitempty"`
	LastHTTP      int                 `json:"last_http,omitempty"`
	BalanceResult string              `json:"balance_result,omitempty"`
}

const platformColumns = `provider,name,enabled,COALESCE(length(api_key_box),0)>0,base_url,config,revision,balance,observed_at,tested_at,last_result,last_http,balance_result`
const clearPlatformResults = `,balance=NULL,observed_at=NULL,tested_at=NULL,last_result='',last_http=0,balance_result=''`

func scanPlatform(row scanner, extra ...any) (p VerificationPlatform, err error) {
	var rules []byte
	fields := []any{&p.Provider, &p.Name, &p.Enabled, &p.HasAPIKey, &p.BaseURL, &rules, &p.Revision,
		&p.Balance, &p.ObservedAt, &p.TestedAt, &p.LastResult, &p.LastHTTP, &p.BalanceResult}
	err = row.Scan(append(fields, extra...)...)
	if err == nil {
		err = json.Unmarshal(rules, &p.Config)
	}
	return
}

func (c Config) VerificationPlatforms(ctx context.Context) ([]VerificationPlatform, error) {
	rows, err := c.DB.QueryContext(ctx, "SELECT "+platformColumns+" FROM verification_platforms ORDER BY sort_order,provider")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	platforms := []VerificationPlatform{}
	for rows.Next() {
		p, err := scanPlatform(rows)
		if err != nil {
			return nil, err
		}
		platforms = append(platforms, p)
	}
	return platforms, rows.Err()
}

type PlatformInput struct {
	Name     *string              `json:"name"`
	BaseURL  *string              `json:"base_url"`
	APIKey   *string              `json:"api_key"`
	Enabled  *bool                `json:"enabled"`
	Config   *verification.Config `json:"config"`
	Revision *int64               `json:"revision"`
}

// SaveVerificationPlatform creates a new record for an empty ID. A changed
// destination must never implicitly inherit a credential for the old server.
func (c Config) SaveVerificationPlatform(ctx context.Context, id string, in PlatformInput) (result VerificationPlatform, err error) {
	err = c.Write(ctx, func(tx *sql.Tx) error {
		var old VerificationPlatform
		var box []byte
		create := id == ""
		if create {
			id = secret.ID()
		} else {
			// Only a replacement key needs comparison with the encrypted value.
			columns := platformColumns
			var extra []any
			if in.APIKey != nil {
				columns += ",api_key_box"
				extra = []any{&box}
			}
			var e error
			old, e = scanPlatform(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM verification_platforms WHERE provider=?", id), extra...)
			if e != nil {
				return e
			}
			if in.Revision != nil && *in.Revision != old.Revision {
				return ErrPlatformChanged
			}
		}
		if in.Enabled == nil && in.BaseURL == nil && in.Name == nil && in.Config == nil && in.APIKey == nil {
			return InvalidInput("请提供平台设置")
		}
		p := old
		if in.Name != nil {
			p.Name = strings.TrimSpace(*in.Name)
		}
		if p.Name == "" || utf8.RuneCountInString(p.Name) > 100 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
			return InvalidInput("平台名称须为 1 至 100 个字符")
		}
		if in.Enabled != nil {
			p.Enabled = *in.Enabled
		}
		if in.BaseURL != nil {
			p.BaseURL = ""
			if raw := strings.TrimSpace(*in.BaseURL); raw != "" {
				var ok bool
				if p.BaseURL, ok = verification.ParseBaseURL(raw); !ok {
					return InvalidInput("API 地址仅支持 http 或 https，不能包含账号密码、查询参数或片段")
				}
			}
		}
		if p.Enabled && p.BaseURL == "" {
			return InvalidInput("启用前请填写 API 地址")
		}
		if in.Config != nil {
			p.Config = *in.Config
		}
		var rules []byte
		if create || in.Config != nil {
			if err := p.Config.Validate(); err != nil {
				return InvalidInput(err.Error())
			}
			var err error
			rules, err = json.Marshal(p.Config)
			if err != nil {
				return InvalidInput("接口配置无效")
			}
		}
		needsKey := p.Config.NeedsKey()
		if old.HasAPIKey && p.BaseURL != old.BaseURL && in.APIKey == nil && needsKey {
			return InvalidInput("更换 API 地址时，请重新填写 API Key 或先清除原密钥")
		}
		keyChanged := false
		if !needsKey {
			if in.APIKey != nil {
				return InvalidInput("当前接口未启用鉴权，请移除 API Key")
			}
			keyChanged = old.HasAPIKey
		} else if in.APIKey != nil {
			key := strings.TrimSpace(*in.APIKey)
			if key == "" || len(key) > 16384 || strings.IndexFunc(key, func(r rune) bool { return r <= ' ' || r >= 127 }) >= 0 {
				return InvalidInput("请输入有效的 API Key")
			}
			current, _ := c.Vault.Token(verificationKeyScope, id, box)
			if key != current {
				box = c.Vault.Seal(verificationKeyScope, id, key)
				keyChanged = true
			}
		}
		if p.Enabled && needsKey && !old.HasAPIKey && len(box) == 0 {
			return InvalidInput("启用验证平台前请填写 API Key")
		}
		if create {
			result, err = scanPlatform(tx.QueryRowContext(ctx, `INSERT INTO verification_platforms(provider,name,base_url,enabled,config,api_key_box,sort_order)
			VALUES(?,?,?,?,?,?,(SELECT COALESCE(max(sort_order)+1,0) FROM verification_platforms)) RETURNING `+platformColumns, id, p.Name, p.BaseURL, p.Enabled, string(rules), box))
			return err
		}
		if in.Config != nil {
			// Compare canonical JSON so empty optional maps do not reset probe results.
			previous, err := json.Marshal(old.Config)
			if err != nil {
				return err
			}
			if bytes.Equal(previous, rules) {
				rules = nil
			}
		}
		changed := keyChanged || p.BaseURL != old.BaseURL || rules != nil
		if !changed {
			result = old
			if p.Name == old.Name && p.Enabled == old.Enabled {
				return nil
			}
			result.Name, result.Enabled = p.Name, p.Enabled
			return tx.QueryRowContext(ctx, "UPDATE verification_platforms SET name=?,enabled=?,revision=revision+1 WHERE provider=? RETURNING revision",
				p.Name, p.Enabled, id).Scan(&result.Revision)
		}
		query := "UPDATE verification_platforms SET name=?,enabled=?,base_url=?,revision=revision+1" + clearPlatformResults
		args := []any{p.Name, p.Enabled, p.BaseURL}
		if rules != nil {
			query += ",config=?"
			args = append(args, string(rules))
		}
		if keyChanged {
			query += ",api_key_box=?"
			args = append(args, box)
		}
		result, err = scanPlatform(tx.QueryRowContext(ctx, query+" WHERE provider=? RETURNING "+platformColumns, append(args, id)...))
		return err
	})
	return
}

func (c Config) ClearVerificationKey(ctx context.Context, id string, revision int64) (VerificationPlatform, error) {
	p, err := scanPlatform(c.DB.QueryRowContext(ctx, `UPDATE verification_platforms SET enabled=0,revision=revision+(api_key_box IS NOT NULL OR enabled=1),api_key_box=NULL`+clearPlatformResults+
		" WHERE provider=? AND revision=? RETURNING "+platformColumns, id, revision))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrPlatformChanged
	}
	return p, err
}

func (c Config) DeleteVerificationPlatform(ctx context.Context, id string, revision int64) error {
	res, err := c.DB.ExecContext(ctx, "DELETE FROM verification_platforms WHERE provider=? AND revision=?", id, revision)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrPlatformChanged
	}
	return err
}

// MoveVerificationPlatform changes the next execution's order without invalidating an
// active request. The payload is constant-size regardless of platform count.
func (c Config) MoveVerificationPlatform(ctx context.Context, id, target string) error {
	if target == "" || target == id {
		return InvalidInput("排序目标无效")
	}
	return c.Write(ctx, func(tx *sql.Tx) error {
		var from, to int
		if err := tx.QueryRowContext(ctx, "SELECT a.sort_order,b.sort_order FROM verification_platforms a,verification_platforms b WHERE a.provider=? AND b.provider=?", id, target).Scan(&from, &to); err != nil {
			return err
		}
		step := 1
		if from < to {
			step = -1
		}
		_, err := tx.ExecContext(ctx, `UPDATE verification_platforms SET sort_order=CASE WHEN provider=? THEN ? ELSE sort_order+? END WHERE sort_order BETWEEN ? AND ?`, id, to, step, min(from, to), max(from, to))
		return err
	})
}
