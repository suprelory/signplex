// Package verification provides Turnstile tasks and platform account balances.
package verification

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
)

const (
	PigeonW          = "pigeonw"
	SolverQ          = "solverq"
	CloudflareSolver = "cloudflare-solver" // Self-hosted; it has no balance endpoint.
)

type Snapshot struct {
	Balance   string            `json:"balance"`
	Limits    map[string]string `json:"limits,omitempty"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
}

func ReadBalance(ctx context.Context, provider, key string, transport http.RoundTripper, userAgent func(context.Context) (string, error)) (*Snapshot, Outcome) {
	var req *http.Request
	var err error
	switch provider {
	case PigeonW:
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, "https://cloudflare.pigeonw.com/balance", nil)
	case SolverQ:
		body, _ := json.Marshal(map[string]string{"clientKey": key})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, "https://solver.000.moe/getBalance", bytes.NewReader(body))
	default:
		return nil, Outcome{Code: "unknown_provider"}
	}
	if err != nil {
		return nil, Outcome{Code: "invalid_url"}
	}
	if provider == PigeonW {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, f := outbound.Send(outbound.NewHTTPClient(transport), userAgent, false, req)
	if f != nil {
		return nil, Outcome{Code: f.Code, HTTP: f.HTTP, NetworkCause: f.Network.Cause}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 3 {
		return nil, responseFailure(provider, resp.StatusCode, "")
	}
	const limit = 32 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode/100 != 2 && (err != nil || len(body) > limit) {
		return nil, responseFailure(provider, resp.StatusCode, "")
	}
	if err != nil {
		return nil, Outcome{Code: "network", HTTP: resp.StatusCode, NetworkCause: outbound.BodyReadFailure(req, resp, err).Network.Cause}
	}
	if len(body) > limit {
		return nil, Outcome{Code: "response_too_large", HTTP: resp.StatusCode}
	}
	root, _ := checkinrule.Decode(body)
	fields, _ := root.(map[string]any)
	errorID, validID := fields["errorId"].(json.Number)
	code, _ := fields["errorCode"].(string)
	if resp.StatusCode/100 != 2 || code != "" || (validID && !checkinrule.Equal(errorID, json.Number("0"))) {
		return nil, responseFailure(provider, resp.StatusCode, code)
	}
	balance, valid := decimal(fields["balance"])
	if !validID || !valid {
		return nil, Outcome{Code: "invalid_response", HTTP: resp.StatusCode}
	}
	s := &Snapshot{Balance: balance}
	if provider == PigeonW {
		s.Limits = make(map[string]string)
		for _, field := range []string{"quota_total", "quota_used", "daily_limit", "daily_used", "rpm_limit", "concurrency_limit", "in_flight"} {
			if value, ok := decimal(fields[field]); ok {
				s.Limits[field] = value
			}
		}
		if value, ok := fields["expires_at"].(string); ok {
			if at, err := time.Parse(time.RFC3339, value); err == nil {
				s.ExpiresAt = &at
			}
		}
	}
	return s, Outcome{Code: "ok", HTTP: resp.StatusCode}
}

// Only numeric JSON fields are eligible for storage and display.
func decimal(value any) (string, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return "", false
	}
	return checkinrule.Decimal(n)
}

func responseFailure(provider string, status int, code string) Outcome {
	// SolverQ documents this site-specific limit as both a task error (200) and a 429.
	if provider == SolverQ && code == "ERROR_TOO_MUCH_REQUESTS" && (status == http.StatusOK || status == http.StatusTooManyRequests) {
		return Outcome{Code: "site_failure_limit", HTTP: status, UpstreamCode: code}
	}
	o := Outcome{HTTP: status}
	if status == http.StatusTooManyRequests {
		o.Code = "rate_limit"
		if provider == PigeonW {
			switch code {
			case "ERROR_DAILY_LIMIT":
				o.Code, o.UpstreamCode = "daily_limit", code
			case "ERROR_RATE_LIMIT":
				o.Code, o.UpstreamCode = "rpm_limit", code
			case "ERROR_CONCURRENCY_LIMIT":
				o.Code, o.UpstreamCode = "concurrency_limit", code
			}
		}
		return o
	}
	if status/100 == 3 {
		o.Code = "redirect"
		return o
	}
	switch code {
	case "ERROR_KEY_DOES_NOT_EXIST":
		o.Code = "key_invalid"
	case "ERROR_ZERO_BALANCE":
		o.Code = "insufficient_balance"
	case "ERROR_NO_SLOT_AVAILABLE":
		o.Code = "platform_busy"
	case "ERROR_KEY_DENIED_ACCESS":
		if provider == PigeonW {
			o.Code = "account_disabled"
		}
	case "ERROR_ACCOUNT_EXPIRED":
		if provider == PigeonW {
			o.Code = "account_expired"
		}
	case "ERROR_SERVICE_UNAVAILABLE":
		if provider == PigeonW {
			o.Code = "platform_unavailable"
		}
	case "ERROR_SERVICE_UNAVALIABLE": // SolverQ's documented spelling
		if provider == SolverQ {
			o.Code = "platform_unavailable"
		}
	}
	if o.Code != "" {
		o.UpstreamCode = code // Only the exact provider codes recognized above are safe.
		return o
	}
	switch {
	case status == http.StatusUnauthorized:
		o.Code = "key_invalid"
	case status == http.StatusForbidden:
		o.Code = "forbidden"
	case status == http.StatusPaymentRequired:
		o.Code = "insufficient_balance"
	case status == http.StatusNotFound && provider == CloudflareSolver:
		o.Code = "endpoint_not_found" // Usually a wrong path prefix in the saved address.
	case status >= 500:
		o.Code = "platform_unavailable"
	case status/100 == 2:
		o.Code = "business_error"
	default:
		o.Code = "http_error"
	}
	return o
}
