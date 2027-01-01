package verification

import (
	"context"
	"crypto/rand"
	"net/url"
	"strings"
)

// Platform is private to a single execution.
type Platform struct {
	Name    string  `json:"name"`
	BaseURL string  `json:"base_url"`
	Config  *Config `json:"config"`
	Key     string  `json:"-"`
}

// Private and container hosts are valid self-hosted deployments. Credentials,
// queries and fragments never belong in a base address.
func ParseBaseURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "?#\\") || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"), true
}

// CheckConnection uses only the configured read-only checks. The second
// request is optional and runs only after the first succeeds.
func (c TaskClient) CheckConnection(ctx context.Context, p Platform) Outcome {
	if p.Config == nil || p.Config.Test.Mode != "custom" || p.Config.Test.Request == nil {
		return Outcome{Code: "unknown_provider", Phase: "validate"}
	}
	base, ok := ParseBaseURL(p.BaseURL)
	if !ok {
		return Outcome{Code: "invalid_url", Phase: "validate"}
	}
	p.BaseURL = base
	test := p.Config.Test
	_, o := c.request(ctx, p, *test.Request, "health", nil, nil)
	o.Phase = "health"
	if o.Code != "ok" || test.Verify == nil {
		return o
	}
	_, o = c.request(ctx, p, *test.Verify, "auth", map[string]string{"task_id": "signplex-probe-" + rand.Text()}, nil)
	o.Phase = "auth"
	return o
}
