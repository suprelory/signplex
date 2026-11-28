package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"
)

type Failure struct {
	Code           string
	HTTP           int
	RetryAfter     time.Duration
	Challenge      string // Recognized verification-page signature, never upstream text.
	Detail         string // Local diagnostic with fixed protocol field names, never response values.
	UncertainWrite bool   // A challenge page or server error after a POST cannot establish an application-level rejection.
}

func (f *Failure) Error() string { return f.Code }
func (f *Failure) Temporary() bool {
	switch f.Code {
	case "network", "proxy_unavailable", "remote_unavailable", "rate_limit", "settings_unavailable", "session_busy", "session_unavailable":
		return true
	}
	return false
}
func (f *Failure) NeedsAction() bool {
	switch f.Code {
	case "password_rejected", "identity_unverified", "auth_invalid", "remote_user_id_required", "remote_user_id_invalid", "scope_denied", "proxy_auth", "feature_disabled", "interaction_required",
		"custom_request_invalid", "custom_response_conflict", "credential_unreadable", "anyrouter_cookie_required", "protection_invalid",
		"verification_failed", "verification_config_changed", "verification_canceled", "verification_interrupted", "turnstile_sitekey_missing", "turnstile_config_required",
		"refresh_invalid", "session_binding", "identity_changed", "credential_changed", "status_mapping", "endpoint_missing", "session_revoked", "session_invalid", "cookie_missing":
		return true
	}
	return false
}

func RetryAfter(header string) time.Duration {
	if n, err := strconv.ParseUint(header, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}
func NewHTTPClient(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Send applies the current global User-Agent and returns only sanitized transport errors.
func Send(client *http.Client, userAgent func(context.Context) (string, error), proxied bool, req *http.Request) (*http.Response, *Failure) {
	ua, err := userAgent(req.Context())
	if err != nil {
		return nil, &Failure{Code: "settings_unavailable"}
	}
	req.Header.Set("User-Agent", ua)
	if tokenUA, f := applyTurnstile(req); f != nil {
		return nil, f
	} else if tokenUA != "" {
		req.Header.Set("User-Agent", tokenUA)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrAuth) {
			return nil, &Failure{Code: "proxy_auth", HTTP: http.StatusProxyAuthRequired}
		}
		if proxied {
			return nil, &Failure{Code: "proxy_unavailable"}
		}
		return nil, &Failure{Code: "network"}
	}
	return resp, nil
}

// ProbeGET makes an anonymous diagnostic request and returns a sanitized failure category.
func ProbeGET(ctx context.Context, client *http.Client, target, ua string) (*http.Response, *Failure) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, &Failure{Code: "invalid_url"}
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err == nil {
		if resp.StatusCode != http.StatusProxyAuthRequired {
			return resp, nil
		}
		resp.Body.Close()
		return nil, &Failure{Code: "proxy_auth", HTTP: http.StatusProxyAuthRequired}
	}
	if errors.Is(err, ErrAuth) {
		return nil, &Failure{Code: "proxy_auth", HTTP: http.StatusProxyAuthRequired}
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return nil, &Failure{Code: "timeout"}
	}
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	if errors.As(err, &cert) || errors.As(err, &record) || errors.As(err, &alert) {
		return nil, &Failure{Code: "tls_error"}
	}
	// x/net's SOCKS dialer exposes these two authentication errors without a typed code.
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		switch cause.Error() {
		case "username/password authentication failed", "no acceptable authentication methods":
			return nil, &Failure{Code: "proxy_auth"}
		}
	}
	return nil, &Failure{Code: "proxy_unavailable"}
}
