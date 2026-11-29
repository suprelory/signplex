package checkin

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"signplex/internal/service"
)

func (j claim) operation() string {
	if j.State == "submitting" {
		return "submit"
	}
	if j.verify {
		return "verify"
	}
	return "status"
}

func stepLevel(j claim, operation string, o result) slog.Level {
	if o.state == j.priorState && o.reason == j.priorReason {
		return slog.LevelDebug
	}
	switch o.state {
	case "failed", "unknown", "needs_action", "expired":
		return slog.LevelWarn
	}
	// A contradictory receipt or a lost write response matters even when a
	// later read may confirm the submission.
	if o.reason == "date_mismatch" || operation == "submit" && (o.reason == "network" || o.reason == "proxy_unavailable") {
		return slog.LevelWarn
	}
	if o.next != nil || o.state == "checking" || o.state == "submitting" || o.reason == "protection_ready" || o.reason == "session_valid" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func (w Runner) logStep(ctx context.Context, j claim, operation string, o result) {
	level := stepLevel(j, operation, o)
	if w.Logger == nil || !w.Logger.Enabled(ctx, level) {
		return
	}
	attrs := []slog.Attr{
		slog.Int64("run_id", j.ID), slog.String("site_id", j.SiteID), slog.String("account_id", j.AccountID),
		slog.String("site_kind", j.SiteKind), slog.String("target_day", j.Day), slog.String("timezone", j.Timezone),
		slog.Int("credential_version", j.account.Version), slog.String("step", j.State), slog.String("operation", operation),
		slog.String("previous_state", j.priorState),
		slog.String("state", o.state), slog.String("reason", o.reason), slog.Int("retry_count", o.tries),
		slog.Int64("elapsed_ms", w.Now().Sub(j.started).Milliseconds()),
	}
	if operation != "recovery" && (o.http > 0 || o.network.Cause != "") {
		method := http.MethodGet
		if operation == "submit" {
			method = http.MethodPost
			if j.site.CustomHTTP != nil {
				method = j.site.CustomHTTP.Submit.Request.Method
			}
		}
		if o.network.Method != "" {
			method = o.network.Method
		}
		attrs = append(attrs, slog.String("method", method), slog.Bool("proxied", j.route.Key != ""))
	}
	if o.http > 0 {
		attrs = append(attrs, slog.Int("http_status", o.http))
	}
	if o.network.Cause != "" {
		attrs = append(attrs, slog.String("network_cause", o.network.Cause))
	}
	day := j.RemoteDay
	if o.record != nil {
		day = o.record.Day
	}
	if o.day != "" {
		day = o.day
	}
	if _, err := time.Parse(time.DateOnly, day); err == nil {
		attrs = append(attrs, slog.String("remote_day", day))
	}
	if o.next != nil {
		attrs = append(attrs, slog.Time("next_try_at", time.Unix(*o.next, 0).UTC()))
	}
	w.Logger.LogAttrs(ctx, level, "check-in step finished", attrs...)
}

func (w Runner) logAccountTest(ctx context.Context, site service.Site, account service.Account, r AccountTest, started time.Time) {
	level := slog.LevelWarn
	switch r.Status {
	case "ready", "already_signed", "session_valid", "custom_config_valid":
		level = slog.LevelInfo
	}
	if w.Logger == nil || !w.Logger.Enabled(ctx, level) {
		return
	}
	attrs := []slog.Attr{
		slog.String("site_id", site.ID), slog.String("account_id", account.ID), slog.String("site_kind", site.Kind),
		slog.Int("credential_version", account.Version), slog.String("result", r.Status), slog.String("timezone", site.Timezone),
		slog.Bool("proxy_configured", account.EffectiveProxyID(site) != ""), slog.Int64("elapsed_ms", w.Now().Sub(started).Milliseconds()),
	}
	if r.HTTP > 0 {
		attrs = append(attrs, slog.Int("http_status", r.HTTP))
	}
	if r.network.Cause != "" {
		attrs = append(attrs, slog.String("network_cause", r.network.Cause), slog.String("method", r.network.Method))
	} else if r.HTTP > 0 {
		attrs = append(attrs, slog.String("method", http.MethodGet))
	}
	if _, err := time.Parse(time.DateOnly, r.Day); err == nil {
		attrs = append(attrs, slog.String("remote_day", r.Day))
	}
	// Custom response fields and scalar strings may contain credentials.
	switch string(r.Value) {
	case "true", "false":
		attrs = append(attrs, slog.Bool("status_value", string(r.Value) == "true"))
	}
	w.Logger.LogAttrs(ctx, level, "account connection tested", attrs...)
}
