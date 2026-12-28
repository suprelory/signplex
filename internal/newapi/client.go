package newapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"signplex/internal/acw"
	"signplex/internal/outbound"
	"signplex/internal/routersession"
)

type Client struct {
	http      *http.Client
	userAgent func(context.Context) (string, error)
	route     outbound.Route
	*rateCache
}

type rateCache struct {
	quotaRates sync.Map // route revision and base URL (including deployment path) -> cachedQuotaRate
	rateLoads  singleflight.Group
}

type Credentials struct {
	Token  string `json:"-"`
	UserID int64
}

func New(transport http.RoundTripper, userAgent func(context.Context) (string, error)) *Client {
	return &Client{
		http:      outbound.NewHTTPClient(transport),
		userAgent: userAgent,
		rateCache: &rateCache{},
	}
}

func (c *Client) Via(r outbound.Route) *Client {
	if r.Transport == nil {
		return c
	}
	return &Client{
		http:      &http.Client{Transport: r.Transport, Timeout: c.http.Timeout, CheckRedirect: c.http.CheckRedirect},
		userAgent: c.userAgent,
		route:     r,
		rateCache: c.rateCache,
	}
}

type Failure = outbound.Failure

type envelope struct {
	Success *bool           `json:"success"`
	Code    string          `json:"code"`
	Key     string          `json:"message_key"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (e envelope) messageKey() string {
	if e.Key != "" {
		return e.Key
	}
	return e.Message
}

// Old New API releases return localized authentication errors without a code.
func legacyAuthFailure(credentials Credentials, e envelope) string {
	if credentials.Token == "" {
		return ""
	}
	switch e.messageKey() {
	case "auth.user_id_not_provided", "Unauthorized, New-Api-User header not provided",
		"无权进行此操作，未提供 New-Api-User", "無權進行此操作，未提供 New-Api-User":
		return "remote_user_id_required"
	case "auth.user_id_format_error", "Unauthorized, New-Api-User header format error",
		"无权进行此操作，New-Api-User 格式错误", "無權進行此操作，New-Api-User 格式錯誤",
		"auth.user_id_mismatch", "Unauthorized, New-Api-User does not match logged in user",
		"无权进行此操作，New-Api-User 与登录用户不匹配", "無權進行此操作，New-Api-User 與登入使用者不匹配":
		return "remote_user_id_invalid"
	case "auth.access_token_invalid", "Unauthorized, invalid access token",
		"无权进行此操作，access token 无效", "無權進行此操作，access token 無效":
		return "auth_invalid"
	}
	return ""
}

func (c *Client) requestData(ctx context.Context, method, url string, credentials Credentials) (json.RawMessage, int, *Failure) {
	// Shield state belongs only to this read and its bounded retries. Public
	// metadata never adopts a session cookie or shares one with another account.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.requestDataWithChallenge(ctx, method, url, credentials, &statusProtection{}, 0)
}

type statusProtection struct {
	cookies routersession.State
	ua      string
	pinned  bool
}

func (c *Client) requestDataWithChallenge(ctx context.Context, method, url string, credentials Credentials, shield *statusProtection, challengeAttempts int) (json.RawMessage, int, *Failure) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, 0, &Failure{Code: "invalid_url"}
	}
	for _, cookie := range shield.cookies.Cookies(req.URL, req.URL, time.Now()) {
		req.AddCookie(cookie)
	}
	if credentials.Token != "" {
		req.Header.Set("Authorization", "Bearer "+credentials.Token)
		if credentials.UserID > 0 {
			req.Header.Set("New-Api-User", strconv.FormatInt(credentials.UserID, 10))
		}
	}
	userAgent := func(ctx context.Context) (string, error) {
		if shield.pinned {
			return shield.ua, nil
		}
		ua, err := c.userAgent(ctx)
		if err == nil {
			shield.ua, shield.pinned = ua, true
		}
		return ua, err
	}
	resp, failure := outbound.Send(c.http, userAgent, c.route.Key != "", req)
	if failure != nil {
		return nil, failure.HTTP, failure
	}
	shield.ua = req.UserAgent()
	defer resp.Body.Close()
	status := resp.StatusCode
	fail := func(code string) (json.RawMessage, int, *Failure) {
		return nil, status, &Failure{Code: code, HTTP: status, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	switch {
	case status == http.StatusProxyAuthRequired && c.route.Key != "":
		return fail("proxy_auth")
	case status == 429:
		return fail("rate_limit")
	case status >= 300 && status < 400:
		return fail("redirect")
	}
	var cookies []*http.Cookie
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case "acw_tc", "cdn_sec_tc", "acw_sc__v2":
			cookies = append(cookies, cookie)
		}
	}
	if _, err := shield.cookies.Merge(req.URL, req.URL, cookies, time.Now()); err != nil {
		return fail("protection_invalid")
	}
	limit := 2 << 20
	if status == http.StatusUnauthorized || status >= 500 {
		limit = 16 << 10
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if readErr == nil && len(body) <= limit && (status/100 == 2 || status == 403) && !outbound.TurnstilePage(body) && !strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") && acw.IsChallenge(body) {
		if method == http.MethodGet && challengeAttempts < 2 {
			if answer := acw.Solve(body); answer != "" {
				if _, err := shield.cookies.Merge(req.URL, req.URL, []*http.Cookie{{Name: "acw_sc__v2", Value: answer, Path: "/", MaxAge: 3600}}, time.Now()); err != nil {
					return fail("protection_invalid")
				}
				_ = resp.Body.Close()
				return c.requestDataWithChallenge(ctx, method, url, credentials, shield, challengeAttempts+1)
			}
		}
		return nil, status, &Failure{Code: "interaction_required", HTTP: status, Challenge: "acw_sc__v2", UncertainWrite: method != http.MethodGet, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	var e envelope
	err = json.Unmarshal(body, &e)
	if outbound.TurnstilePage(body) && readErr == nil {
		return nil, status, outbound.TurnstileFailure(resp, true)
	}
	if readErr == nil && err == nil && len(body) <= limit && (e.Success == nil || !*e.Success) && outbound.TurnstileMessage(e.Key, e.Code, e.Message) {
		uncertain := e.Success == nil || len(e.Data) > 0 && string(e.Data) != "null" && string(e.Data) != "{}"
		return nil, status, outbound.TurnstileFailure(resp, uncertain)
	}
	if status >= 500 {
		return fail("remote_unavailable")
	}
	if status == http.StatusUnauthorized {
		if err == nil {
			if code := legacyAuthFailure(credentials, e); code != "" {
				return fail(code)
			}
		}
		return fail("auth_invalid")
	}
	if readErr != nil {
		return nil, status, outbound.BodyReadFailure(req, resp, readErr)
	}
	if len(body) > limit {
		return fail("response_too_large")
	}
	if status == 403 {
		if err == nil && e.Code == "ACCESS_TOKEN_SCOPE_DENIED" {
			return fail("scope_denied")
		}
		return fail("forbidden")
	}
	if status < 200 || status >= 300 {
		return fail("http_error")
	}
	if err != nil || e.Success == nil {
		detail := "响应缺少布尔字段 success"
		if err != nil {
			detail = "响应不符合 New API 的 JSON 格式"
			if !json.Valid(body) {
				detail = "响应不是有效的 JSON"
			}
		}
		return nil, status, &Failure{Code: "invalid_response", HTTP: status, Detail: detail}
	}
	if !*e.Success {
		if code := legacyAuthFailure(credentials, e); code != "" {
			return fail(code)
		}
		switch e.messageKey() {
		case "Already checked in today":
			return fail("duplicate")
		case "Check-in feature is not enabled":
			return fail("feature_disabled")
		}
		return fail("business_error")
	}
	return e.Data, status, nil
}

func (c *Client) request(ctx context.Context, method, url string, credentials Credentials, data any) (int, *Failure) {
	raw, status, f := c.requestData(ctx, method, url, credentials)
	if f != nil {
		return status, f
	}
	if json.Unmarshal(raw, data) != nil {
		return status, &Failure{Code: "invalid_response", HTTP: status}
	}
	return status, nil
}

type Flags struct {
	HTTP      int       `json:"-"`
	Enabled   bool      `json:"checkin_enabled"`
	Turnstile bool      `json:"turnstile_check"`
	SiteKey   string    `json:"turnstile_site_key"`
	QuotaRate QuotaRate `json:"-"`
}

const CapabilitiesPath = "/api/status"

func (c *Client) Capabilities(ctx context.Context, base string) (Flags, *Failure) {
	raw, status, f := c.requestData(ctx, http.MethodGet, base+CapabilitiesPath, Credentials{})
	if f != nil {
		return Flags{}, f
	}
	var d fields
	flags := Flags{HTTP: status}
	if err := field(raw, "data", "对象", &d); err != nil {
		return Flags{}, invalid(status, err)
	}
	if err := field(d["checkin_enabled"], "data.checkin_enabled", "布尔值", &flags.Enabled); err != nil {
		return Flags{}, invalid(status, err)
	}
	if err := field(d["turnstile_check"], "data.turnstile_check", "布尔值", &flags.Turnstile); err != nil {
		return Flags{}, invalid(status, err)
	}
	flags.QuotaRate = parseQuotaRate(d["quota_per_unit"])
	_ = json.Unmarshal(d["turnstile_site_key"], &flags.SiteKey)
	return flags, nil
}

// Router forks publish this field even when they omit checkin_enabled.
func (c *Client) TurnstileSiteKey(ctx context.Context, base string) (string, *Failure) {
	raw, status, f := c.requestData(ctx, http.MethodGet, base+CapabilitiesPath, Credentials{})
	if f != nil {
		return "", f
	}
	var data struct {
		SiteKey string `json:"turnstile_site_key"`
	}
	if json.Unmarshal(raw, &data) != nil || data.SiteKey == "" {
		return "", &Failure{Code: "turnstile_sitekey_missing", HTTP: status, Challenge: outbound.Turnstile}
	}
	return data.SiteKey, nil
}
