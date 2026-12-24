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
	ErrPlatformChanged  = errors.New("平台配置或测试结果已更新，请查看最新结果")
)

const verificationKeyScope = "verification-platform"

// VerificationCredential is only used inside the worker; never expose its key in an API response.
func (c Config) VerificationCredential(ctx context.Context, provider string) (p verification.Platform, revision int64, err error) {
	var box []byte
	p.Provider = provider
	err = c.DB.QueryRowContext(ctx, "SELECT api_key_box,base_url,revision FROM verification_platforms WHERE provider=? AND enabled=1 AND api_key_box IS NOT NULL", provider).Scan(&box, &p.BaseURL, &revision)
	if err == nil {
		p.Key, err = c.Vault.Token(verificationKeyScope, provider, box)
	}
	return
}

type VerificationPlatform struct {
	Provider   string                 `json:"provider"`
	Enabled    bool                   `json:"enabled"`
	HasAPIKey  bool                   `json:"has_api_key"`
	BaseURL    string                 `json:"base_url,omitempty"` // Cloudflare Solver only.
	Revision   int64                  `json:"revision"`
	Snapshot   *verification.Snapshot `json:"snapshot"`
	ObservedAt *int64                 `json:"observed_at,omitempty"`
	TestedAt   *int64                 `json:"tested_at,omitempty"`
	LastResult string                 `json:"last_result,omitempty"`
	LastHTTP   int                    `json:"last_http,omitempty"`
}

const platformColumns = `provider, enabled, api_key_box IS NOT NULL, base_url, revision, snapshot, observed_at, tested_at, last_result, last_http`
const clearPlatformSnapshot = `, snapshot=NULL, observed_at=NULL, tested_at=NULL, last_result='', last_http=0`

func scanPlatform(row scanner) (p VerificationPlatform, err error) {
	var raw []byte
	err = row.Scan(&p.Provider, &p.Enabled, &p.HasAPIKey, &p.BaseURL, &p.Revision, &raw, &p.ObservedAt, &p.TestedAt, &p.LastResult, &p.LastHTTP)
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

// UpdateVerificationPlatform changes only the provided fields. baseURL applies
// to Cloudflare Solver; an empty value removes it while the platform is disabled.
func (c Config) UpdateVerificationPlatform(ctx context.Context, provider string, enabled *bool, baseURL, apiKey *string) (p VerificationPlatform, err error) {
	err = c.Write(ctx, func(tx *sql.Tx) error {
		var box []byte
		var wasEnabled bool
		var savedURL string
		if err := tx.QueryRowContext(ctx, "SELECT enabled, api_key_box, base_url FROM verification_platforms WHERE provider=?", provider).Scan(&wasEnabled, &box, &savedURL); err != nil {
			return err
		}
		if enabled == nil && baseURL == nil && apiKey == nil {
			return InvalidInput("请提供启用状态、API 地址或 API Key")
		}
		on := wasEnabled
		if enabled != nil {
			on = *enabled
		}
		address := savedURL
		if baseURL != nil {
			if provider != verification.CloudflareSolver {
				return InvalidInput("该验证平台不支持自定义 API 地址")
			}
			address = ""
			if raw := strings.TrimSpace(*baseURL); raw != "" {
				var ok bool
				if address, ok = verification.ParseBaseURL(raw); !ok {
					return InvalidInput("请输入有效的 API 地址：仅支持 http 或 https，不能包含账号密码、查询参数或片段")
				}
			}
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
		if on && provider == verification.CloudflareSolver && address == "" {
			return InvalidInput("启用 Cloudflare Solver 前请填写 API 地址")
		}
		if on && len(box) == 0 {
			return InvalidInput("启用验证平台前请填写 API Key")
		}
		// A new address or key fences in-flight tasks and invalidates old test results.
		changed := keyChanged || address != savedURL
		if changed || on != wasEnabled {
			update := "UPDATE verification_platforms SET enabled=?, api_key_box=?, base_url=?, revision=revision+1"
			if changed {
				update += clearPlatformSnapshot
			}
			if _, err := tx.ExecContext(ctx, update+" WHERE provider=?", on, box, address, provider); err != nil {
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
	return c.probePlatform(ctx, provider, "balance", func(p verification.Platform) (*verification.Snapshot, verification.Outcome) {
		return verification.ReadBalance(ctx, p.Provider, p.Key, transport, c.UserAgent)
	})
}

// TestVerificationPlatform checks a Cloudflare Solver address and key without
// creating a task. The platform has no balance, so no snapshot is recorded.
func (c Config) TestVerificationPlatform(ctx context.Context, provider string, transport http.RoundTripper) (VerificationPlatform, error) {
	if provider != verification.CloudflareSolver {
		return VerificationPlatform{}, sql.ErrNoRows
	}
	return c.probePlatform(ctx, provider, "connection", func(p verification.Platform) (*verification.Snapshot, verification.Outcome) {
		return nil, verification.TaskClient{Transport: transport, UserAgent: c.UserAgent}.CheckConnection(ctx, p)
	})
}

// probePlatform runs a request outside the write lock and records its result
// only if neither a configuration change nor a newer probe intervened.
func (c Config) probePlatform(ctx context.Context, provider, kind string, probe func(verification.Platform) (*verification.Snapshot, verification.Outcome)) (VerificationPlatform, error) {
	var revision, seq int64
	var box []byte
	platform := verification.Platform{Provider: provider}
	err := c.DB.QueryRowContext(ctx, `UPDATE verification_platforms SET probe_seq=probe_seq+1
		WHERE provider=? AND enabled=1 RETURNING revision, probe_seq, api_key_box, base_url`, provider).Scan(&revision, &seq, &box, &platform.BaseURL)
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
		platform.Key = key
		snapshot, outcome = probe(platform)
	}
	var raw *string
	if snapshot != nil {
		data, err := json.Marshal(snapshot)
		if err != nil {
			return VerificationPlatform{}, err
		}
		raw = new(string(data))
	}
	// Configuration writes and newer probes can proceed while the request is in flight.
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
		if outcome.Phase == "" {
			outcome.Phase = kind
		}
		outcome.Log(ctx, c.Logger, "verification platform "+kind+" tested",
			slog.String("provider", provider), slog.Int64("elapsed_ms", c.Now().Sub(started).Milliseconds()))
	}
	return p, err
}
