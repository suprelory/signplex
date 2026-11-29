package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"signplex/internal/verification"
)

var (
	ErrPlatformDisabled = errors.New("请先启用该验证平台并保存设置")
	ErrPlatformChanged  = errors.New("平台配置或额度查询已更新，请查看最新结果")
)

const verificationKeyScope = "verification-platform"

// VerificationCredential is only used inside the worker; never expose it in an API response.
func (c Config) VerificationCredential(ctx context.Context, provider string) (key string, revision int64, err error) {
	var box []byte
	err = c.DB.QueryRowContext(ctx, "SELECT api_key_box,revision FROM verification_platforms WHERE provider=? AND enabled=1 AND api_key_box IS NOT NULL", provider).Scan(&box, &revision)
	if err == nil {
		key, err = c.Vault.Token(verificationKeyScope, provider, box)
	}
	return
}

type VerificationPlatform struct {
	Provider   string                 `json:"provider"`
	Enabled    bool                   `json:"enabled"`
	HasAPIKey  bool                   `json:"has_api_key"`
	Revision   int64                  `json:"revision"`
	Snapshot   *verification.Snapshot `json:"snapshot"`
	ObservedAt *int64                 `json:"observed_at,omitempty"`
	TestedAt   *int64                 `json:"tested_at,omitempty"`
	LastResult string                 `json:"last_result,omitempty"`
	LastHTTP   int                    `json:"last_http,omitempty"`
}

const platformColumns = `provider, enabled, api_key_box IS NOT NULL, revision, snapshot, observed_at, tested_at, last_result, last_http`
const clearPlatformSnapshot = `, snapshot=NULL, observed_at=NULL, tested_at=NULL, last_result='', last_http=0`

func scanPlatform(row scanner) (p VerificationPlatform, err error) {
	var raw []byte
	err = row.Scan(&p.Provider, &p.Enabled, &p.HasAPIKey, &p.Revision, &raw, &p.ObservedAt, &p.TestedAt, &p.LastResult, &p.LastHTTP)
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &p.Snapshot)
	}
	return p, err
}

func (c Config) VerificationPlatforms(ctx context.Context) ([]VerificationPlatform, error) {
	rows, err := c.DB.QueryContext(ctx, "SELECT "+platformColumns+" FROM verification_platforms ORDER BY provider")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var platforms []VerificationPlatform
	for rows.Next() {
		p, err := scanPlatform(rows)
		if err != nil {
			return nil, err
		}
		platforms = append(platforms, p)
	}
	return platforms, rows.Err()
}

func (c Config) UpdateVerificationPlatform(ctx context.Context, provider string, enabled *bool, apiKey *string) (p VerificationPlatform, err error) {
	err = c.Write(ctx, func(tx *sql.Tx) error {
		var box []byte
		var wasEnabled bool
		if err := tx.QueryRowContext(ctx, "SELECT enabled, api_key_box FROM verification_platforms WHERE provider=?", provider).Scan(&wasEnabled, &box); err != nil {
			return err
		}
		if enabled == nil && apiKey == nil {
			return InvalidInput("请提供启用状态或 API Key")
		}
		on := wasEnabled
		if enabled != nil {
			on = *enabled
		}
		keyChanged := false
		if apiKey != nil {
			key := strings.TrimSpace(*apiKey)
			if key == "" || strings.IndexFunc(key, func(r rune) bool { return r <= ' ' || r >= 127 }) >= 0 {
				return InvalidInput("请输入有效的 API Key")
			}
			current, _ := c.Vault.Token(verificationKeyScope, provider, box)
			if key != current {
				box = c.Vault.Seal(verificationKeyScope, provider, key)
				keyChanged = true
			}
		}
		if on && len(box) == 0 {
			return InvalidInput("启用验证平台前请填写 API Key")
		}
		if keyChanged || on != wasEnabled {
			update := "UPDATE verification_platforms SET enabled=?, api_key_box=?, revision=revision+1"
			if keyChanged {
				update += clearPlatformSnapshot
			}
			if _, err := tx.ExecContext(ctx, update+" WHERE provider=?", on, box, provider); err != nil {
				return err
			}
		}
		var err error
		p, err = scanPlatform(tx.QueryRowContext(ctx, "SELECT "+platformColumns+" FROM verification_platforms WHERE provider=?", provider))
		return err
	})
	return
}

func (c Config) ClearVerificationKey(ctx context.Context, provider string) (VerificationPlatform, error) {
	return scanPlatform(c.DB.QueryRowContext(ctx, `UPDATE verification_platforms
		SET enabled=0, revision=revision+(api_key_box IS NOT NULL), api_key_box=NULL`+clearPlatformSnapshot+
		" WHERE provider=? RETURNING "+platformColumns, provider))
}

func (c Config) RefreshVerificationBalance(ctx context.Context, provider string, transport http.RoundTripper) (VerificationPlatform, error) {
	if provider != verification.PigeonW && provider != verification.SolverQ {
		return VerificationPlatform{}, sql.ErrNoRows
	}
	var revision, seq int64
	var box []byte
	err := c.DB.QueryRowContext(ctx, `UPDATE verification_platforms SET probe_seq=probe_seq+1
		WHERE provider=? AND enabled=1 RETURNING revision, probe_seq, api_key_box`, provider).Scan(&revision, &seq, &box)
	if errors.Is(err, sql.ErrNoRows) {
		return VerificationPlatform{}, ErrPlatformDisabled
	}
	if err != nil {
		return VerificationPlatform{}, err
	}

	var snapshot *verification.Snapshot
	started := c.Now()
	outcome := verification.Outcome{Code: "credential_unreadable"}
	if key, err := c.Vault.Token(verificationKeyScope, provider, box); err == nil {
		snapshot, outcome = verification.ReadBalance(ctx, provider, key, transport, c.UserAgent)
	}
	var raw *string
	if snapshot != nil {
		data, err := json.Marshal(snapshot)
		if err != nil {
			return VerificationPlatform{}, err
		}
		raw = new(string(data))
	}
	// Configuration writes and newer probes can proceed while the HTTPS request is in flight.
	now := c.Now().Unix()
	p, err := scanPlatform(c.DB.QueryRowContext(ctx, `UPDATE verification_platforms
		SET tested_at=?, last_result=?, last_http=?, snapshot=COALESCE(?,snapshot),
		    observed_at=CASE WHEN ? IS NULL THEN observed_at ELSE ? END
		WHERE provider=? AND enabled=1 AND revision=? AND probe_seq=? RETURNING `+platformColumns,
		now, outcome.Code, outcome.HTTP, raw, raw, now, provider, revision, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return VerificationPlatform{}, ErrPlatformChanged
	}
	if err == nil {
		outcome.Phase = "balance"
		outcome.Log(ctx, c.Logger, "verification platform balance tested",
			slog.String("provider", provider), slog.Int64("elapsed_ms", c.Now().Sub(started).Milliseconds()))
	}
	return p, err
}
