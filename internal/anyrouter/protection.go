package anyrouter

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"signplex/internal/outbound"
	"signplex/internal/routersession"
)

const ProtectionPath = "/login"

func protectionCookie(name string) bool {
	switch name {
	case "acw_tc", "cdn_sec_tc", "acw_sc__v2":
		return true
	}
	return false
}

func authenticationCookies(state routersession.State) routersession.State {
	out := make(routersession.State, 0, len(state))
	for _, cookie := range state {
		if !protectionCookie(cookie.Name) {
			out = append(out, cookie)
		}
	}
	return out
}

// PrepareProtection fetches public shield cookies before any authenticated API
// request. They are scoped to this operation's proxy/UA and never persisted.
func (c *Client) PrepareProtection(ctx context.Context) (int, *outbound.Failure) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ua, err := c.ua(ctx)
	if err != nil {
		return 0, &outbound.Failure{Code: "settings_unavailable"}
	}
	c.protection = nil
	c.pinnedUA = ua
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.String()+ProtectionPath, nil)
		if err != nil || !routersession.InScope(c.base, req.URL) {
			return 0, &outbound.Failure{Code: "invalid_url"}
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
		for _, cookie := range c.protection.Cookies(c.base, req.URL, c.now()) {
			req.AddCookie(cookie)
		}
		if f := c.renew(ctx); f != nil {
			return 0, f
		}
		resp, f := outbound.Send(c.http, c.userAgent, c.proxied, req)
		if f != nil {
			return f.HTTP, f
		}
		code := resp.StatusCode
		var shield []*http.Cookie
		for _, cookie := range resp.Cookies() {
			if protectionCookie(cookie.Name) {
				shield = append(shield, cookie)
				c.secrets[cookie.Value] = true
			}
		}
		_, mergeErr := c.protection.Merge(c.base, req.URL, shield, c.now())
		const limit = 2 << 20
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		fail := func(codeName string) (int, *outbound.Failure) {
			return code, &outbound.Failure{Code: codeName, HTTP: code, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
		}
		if mergeErr != nil {
			return fail("protection_invalid")
		}
		if readErr != nil {
			return code, outbound.BodyReadFailure(req, resp, readErr)
		}
		if len(raw) > limit {
			return fail("response_too_large")
		}
		switch {
		case code == 429:
			return fail("rate_limit")
		case code == 407 && c.proxied:
			return fail("proxy_auth")
		case code >= 500:
			return fail("remote_unavailable")
		case code/100 == 3:
			return fail("redirect")
		}
		kind := challengePage(raw)
		// A normal login form can contain a CAPTCHA widget without restricting
		// the authenticated API. Diagnose such challenges on the API response.
		if code/100 == 2 && (kind == outbound.Turnstile || kind == "captcha") {
			kind = ""
		}
		if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") {
			kind = "cloudflare"
		}
		if kind == "acw_sc__v2" && (code/100 == 2 || code == 403) && attempt < 2 {
			if value := solveACW(raw); value != "" {
				c.secrets[value] = true
				_, err := c.protection.Merge(c.base, req.URL, []*http.Cookie{{Name: "acw_sc__v2", Value: value, Path: "/", MaxAge: 3600}}, c.now())
				if err != nil {
					return fail("protection_invalid")
				}
				continue
			}
		}
		if kind != "" {
			return code, &outbound.Failure{Code: "interaction_required", HTTP: code, Challenge: kind}
		}
		// A deployment without a login page may still provide the API. Its 404
		// does not imply a challenge or authorize retrying a later submission.
		if code/100 != 2 && code != http.StatusNotFound {
			return fail("http_error")
		}
		return code, c.renew(ctx)
	}
	return 0, &outbound.Failure{Code: "interaction_required", Challenge: "acw_sc__v2"}
}

func (c *Client) userAgent(ctx context.Context) (string, error) {
	if c.pinnedUA != "" {
		return c.pinnedUA, nil
	}
	return c.ua(ctx)
}
