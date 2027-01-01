package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"signplex/internal/verification"
)

func (c Config) RefreshVerificationBalance(ctx context.Context, id string, transport http.RoundTripper) (VerificationPlatform, error) {
	return c.probePlatform(ctx, id, true, transport)
}

func (c Config) TestVerificationPlatform(ctx context.Context, id string, transport http.RoundTripper) (VerificationPlatform, error) {
	return c.probePlatform(ctx, id, false, transport)
}

// Independent probes have separate sequences. In balance-as-test mode both
// actions share one request, one sequence and a single atomic writeback.
func (c Config) probePlatform(ctx context.Context, id string, balance bool, transport http.RoundTripper) (VerificationPlatform, error) {
	p, err := scanPlatform(c.DB.QueryRowContext(ctx, "SELECT "+platformColumns+" FROM verification_platforms WHERE provider=?", id))
	if err != nil {
		return p, err
	}
	shared := p.Config.Test.Mode == "balance"
	if balance && p.Config.Balance == nil || !balance && p.Config.Test.Mode == "none" {
		return p, sql.ErrNoRows
	}
	if !p.Enabled {
		return p, ErrPlatformDisabled
	}
	balance = balance || shared
	column, kind := "probe_seq", "connection"
	if balance {
		column, kind = "balance_seq", "balance"
	}
	var seq int64
	var box []byte
	err = c.DB.QueryRowContext(ctx, "UPDATE verification_platforms SET "+column+"="+column+"+1 WHERE provider=? AND enabled=1 AND revision=? RETURNING "+column+",api_key_box", id, p.Revision).Scan(&seq, &box)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrPlatformChanged
	}
	if err != nil {
		return p, err
	}
	started := c.Now()
	platform := verification.Platform{BaseURL: p.BaseURL, Config: &p.Config}
	client := verification.TaskClient{Transport: transport, UserAgent: c.UserAgent}
	var remaining *string
	outcome := verification.Outcome{Code: "credential_unreadable"}
	if p.Config.NeedsKey() {
		platform.Key, err = c.Vault.Token(verificationKeyScope, id, box)
	}
	if err == nil {
		if balance {
			remaining, outcome = client.ReadBalance(ctx, platform)
		} else {
			outcome = client.CheckConnection(ctx, platform)
		}
	}
	now := c.Now().Unix()
	var updates []string
	var args []any
	if !balance || shared {
		updates = append(updates, "tested_at=?,last_result=?,last_http=?")
		args = append(args, now, outcome.Code, outcome.HTTP)
	} else {
		updates = append(updates, "balance_result=?")
		args = append(args, outcome.Code)
	}
	// Failed queries leave both the last reading and its timestamp intact.
	if remaining != nil {
		updates = append(updates, "balance=?,observed_at=?")
		args = append(args, *remaining, now)
	}
	args = append(args, id, p.Revision, seq)
	p, err = scanPlatform(c.DB.QueryRowContext(ctx, "UPDATE verification_platforms SET "+strings.Join(updates, ",")+
		" WHERE provider=? AND enabled=1 AND revision=? AND "+column+"=? RETURNING "+platformColumns, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrPlatformChanged
	}
	if err == nil {
		if outcome.Phase == "" {
			outcome.Phase = kind
		}
		outcome.Log(ctx, c.Logger, "verification platform "+kind+" tested", slog.String("provider", id), slog.Int64("elapsed_ms", c.Now().Sub(started).Milliseconds()))
	}
	return p, err
}
