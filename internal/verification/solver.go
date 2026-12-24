package verification

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"strings"
)

// Platform is one provider's saved configuration. Key is a secret: never log
// it or return it in an API response.
type Platform struct {
	Provider string
	BaseURL  string // Cloudflare Solver address; hosted providers use fixed hosts.
	Key      string
}

func (p Platform) endpoint(path string) string {
	switch p.Provider {
	case PigeonW:
		return "https://cloudflare.pigeonw.com" + path
	case SolverQ:
		return "https://solver.000.moe" + path
	}
	return p.BaseURL + path
}

// ParseBaseURL normalizes a Cloudflare Solver address: http or https with an
// optional path prefix, without trailing slashes, credentials, query or
// fragment. Private, loopback and container hostnames stay allowed because
// the administrator chooses where the self-hosted service runs.
func ParseBaseURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "?#") || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"), true
}

// CheckConnection tests a Cloudflare Solver without creating a task. It reads
// the public health endpoint, then polls a random task ID that cannot exist:
// the Solver answers ERROR_WRONG_CAPTCHA_ID only after accepting the key.
func (c TaskClient) CheckConnection(ctx context.Context, p Platform) Outcome {
	if p.Provider != CloudflareSolver {
		return Outcome{Code: "unknown_provider", Phase: "validate"}
	}
	base, ok := ParseBaseURL(p.BaseURL)
	if !ok {
		return Outcome{Code: "invalid_url", Phase: "validate"}
	}
	p.BaseURL = base
	// Send the key only after the address answers like a Solver.
	health, o := c.request(ctx, Platform{Provider: p.Provider, BaseURL: base}, http.MethodGet, p.endpoint("/health"), nil, nil)
	o.Phase = "health"
	if o.Code == "ok" && health.Status != "ok" {
		o.Code = "invalid_response"
	}
	if o.Code != "ok" {
		return o
	}
	reply, o := c.request(ctx, p, http.MethodGet, p.endpoint("/result?"+url.Values{"id": {"signplex-probe-" + rand.Text()}}.Encode()), nil, nil)
	o.Phase = "auth"
	if o.HTTP == http.StatusOK && reply.ErrorCode == "ERROR_WRONG_CAPTCHA_ID" {
		return Outcome{Code: "ok", HTTP: o.HTTP, Phase: o.Phase}
	}
	if o.Code == "ok" {
		o.Code = "invalid_response" // A random ID cannot be a pending or finished task.
	}
	return o
}
