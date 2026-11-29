package verification

import (
	"context"
	"log/slog"
)

// Outcome contains only normalized diagnostics and recognized provider error codes.
type Outcome struct {
	Code         string
	HTTP         int
	Phase        string
	UpstreamCode string
	NetworkCause string
}

func (o Outcome) Log(ctx context.Context, logger *slog.Logger, message string, attrs ...slog.Attr) {
	if logger == nil {
		return
	}
	level := slog.LevelInfo
	if o.Code != "ok" {
		level = slog.LevelWarn
	}
	attrs = append(attrs, slog.String("phase", o.Phase), slog.String("result", o.Code))
	if o.HTTP > 0 {
		attrs = append(attrs, slog.Int("http_status", o.HTTP))
	}
	if o.UpstreamCode != "" {
		attrs = append(attrs, slog.String("upstream_code", o.UpstreamCode))
	}
	if o.NetworkCause != "" {
		attrs = append(attrs, slog.String("network_cause", o.NetworkCause))
	}
	logger.LogAttrs(ctx, level, message, attrs...)
}
