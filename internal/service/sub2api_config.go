package service

import (
	"context"
	"database/sql"
	"encoding/json"

	"signplex/internal/sub2api"
)

func (s *Site) validateKind() error {
	switch s.Kind {
	case "new-api":
		if s.Sub2API != nil {
			return InvalidInput("new-api 站点不使用 Sub2API 签到配置")
		}
	case sub2api.Kind:
		if s.Sub2API == nil {
			return InvalidInput("请填写 Sub2API 签到配置")
		}
		if err := s.Sub2API.Validate(); err != nil {
			return InvalidInput(err.Error())
		}
	default:
		return InvalidInput("不支持的站点类型")
	}
	return nil
}

func (s *Site) saveRules(ctx context.Context, tx *sql.Tx) error {
	if s.Kind != sub2api.Kind {
		s.ConfigRevision = 0
		_, err := tx.ExecContext(ctx, "DELETE FROM sub2api_checkin_configs WHERE site_id=?", s.ID)
		return err
	}
	raw, err := json.Marshal(s.Sub2API)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `INSERT INTO sub2api_checkin_configs(site_id,config) VALUES (?,?)
 ON CONFLICT(site_id) DO UPDATE SET config=excluded.config,revision=revision+(config<>excluded.config)
 RETURNING revision`, s.ID, string(raw)).Scan(&s.ConfigRevision)
}

// AccountTokens is a complete manual credential replacement. Only encrypted values are stored.
type AccountTokens struct {
	Token, AuthToken, Refresh string
	ExpiresAt                 *int64
}

func (i AccountTokens) access(kind string) (string, error) {
	if kind != sub2api.Kind {
		if i.AuthToken != "" || i.Refresh != "" || i.ExpiresAt != nil {
			return "", InvalidInput("此站点使用 new-api 访问令牌")
		}
		return i.Token, tokenOK(i.Token)
	}
	if i.Token != "" {
		return "", InvalidInput("Sub2API 账号请填写 auth_token")
	}
	if i.Refresh != "" && tokenOK(i.Refresh) != nil {
		return "", InvalidInput("刷新令牌含无效字符")
	}
	if i.ExpiresAt != nil && (*i.ExpiresAt < 1000000000000 || *i.ExpiresAt > 253402300799999) {
		return "", InvalidInput("token_expires_at 应为 Unix 毫秒时间戳，请检查时间单位")
	}
	return i.AuthToken, tokenOK(i.AuthToken)
}

func (c Config) importSession(ctx context.Context, tx *sql.Tx, a Account, input AccountTokens) error {
	var box, fingerprint []byte
	var due *int64
	if input.Refresh != "" {
		scope := "refresh/" + a.SiteID
		box = c.Vault.Seal(scope, a.ID, input.Refresh)
		fingerprint = c.Vault.Fingerprint(scope, input.Refresh)
		if input.ExpiresAt != nil {
			t := *input.ExpiresAt - 120000
			due = &t
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sub2api_sessions(account_id,refresh_box,refresh_fingerprint,expires_at_ms,refresh_due_ms) VALUES (?,?,?,?,?)
 ON CONFLICT(account_id) DO UPDATE SET refresh_box=excluded.refresh_box,refresh_fingerprint=excluded.refresh_fingerprint,
 expires_at_ms=excluded.expires_at_ms,refresh_due_ms=excluded.refresh_due_ms,revision=revision+1,refresh_owner=NULL,lease_until_ms=NULL,
 failures=0,needs_credentials=0,refresh_result='',last_refresh_ms=NULL,check_identity=(user_id IS NOT NULL)`, a.ID, box, fingerprint, input.ExpiresAt, due)
	return err
}
