package service

import (
	"context"
	"database/sql"
	"encoding/json"

	"signplex/internal/agentrouter"
	"signplex/internal/anyrouter"
	"signplex/internal/customhttp"
	"signplex/internal/sub2api"
)

func (s *Site) validateKind() error {
	if s.Kind != customhttp.Kind && s.CustomHTTP != nil {
		return InvalidInput("此类型站点不使用自定义 HTTP 配置")
	}
	if s.Kind != anyrouter.Kind && s.AnyRouter != nil {
		return InvalidInput("此类型站点不使用 AnyRouter 签到配置")
	}
	if s.Kind != sub2api.Kind && s.Sub2API != nil {
		return InvalidInput("此类型站点不使用 Sub2API 签到配置")
	}
	switch s.Kind {
	case customhttp.Kind:
		if s.CustomHTTP == nil {
			return InvalidInput("请填写自定义 HTTP 签到配置")
		}
		if err := s.CustomHTTP.Validate(); err != nil {
			return InvalidInput(err.Error())
		}
	case "new-api", agentrouter.Kind:
	case anyrouter.Kind:
		if s.AnyRouter == nil {
			s.AnyRouter = &anyrouter.Config{}
		}
		if err := s.AnyRouter.Validate(); err != nil {
			return InvalidInput(err.Error())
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
	s.ConfigRevision = 0
	for _, entry := range []struct {
		kind, table string
		rules       any
	}{
		{sub2api.Kind, "sub2api_checkin_configs", s.Sub2API},
		{anyrouter.Kind, "anyrouter_checkin_configs", s.AnyRouter},
		{customhttp.Kind, "custom_http_checkin_configs", s.CustomHTTP},
	} {
		if entry.kind != s.Kind {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+entry.table+" WHERE site_id=?", s.ID); err != nil {
				return err
			}
			continue
		}
		raw, err := json.Marshal(entry.rules)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO `+entry.table+`(site_id,config) VALUES (?,?)
 ON CONFLICT(site_id) DO UPDATE SET config=excluded.config,revision=revision+(config<>excluded.config)
 RETURNING revision`, s.ID, string(raw)).Scan(&s.ConfigRevision)
		if err != nil {
			return err
		}
	}
	return nil
}

// AccountTokens is a complete manual credential replacement. Only encrypted values are stored.
type AccountTokens struct {
	RemoteUserID                      *int64 // Optional atomic AnyRouter Cookie + user-ID replacement.
	CustomCredentials                 map[string]string
	Username, Password                *string
	AccessToken                       *string // Legacy field, rejected for AnyRouter; use Cookie instead.
	Token, AuthToken, Refresh, Cookie string
	ExpiresAt                         *int64
}

func (i AccountTokens) access(kind string) (string, error) {
	if i.Cookie != "" {
		return "", InvalidInput("此站点使用访问令牌")
	}
	if kind != sub2api.Kind {
		if i.AuthToken != "" || i.Refresh != "" || i.ExpiresAt != nil {
			return "", InvalidInput("此站点使用 New API 访问令牌")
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
