package newapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"

	"golang.org/x/sync/singleflight"

	"signplex/internal/outbound"
)

type Client struct {
	http      *http.Client
	userAgent func(context.Context) (string, error)
	routeKey  string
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
		userAgent: c.userAgent, routeKey: r.Key, rateCache: c.rateCache,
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
func legacyAuthFailure(key string) string {
	switch key {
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
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, 0, &Failure{Code: "invalid_url"}
	}
	if credentials.Token != "" {
		req.Header.Set("Authorization", "Bearer "+credentials.Token)
		if credentials.UserID > 0 {
			req.Header.Set("New-Api-User", strconv.FormatInt(credentials.UserID, 10))
		}
	}
	resp, failure := outbound.Send(c.http, c.userAgent, c.routeKey != "", req)
	if failure != nil {
		return nil, failure.HTTP, failure
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	fail := func(code string) (json.RawMessage, int, *Failure) {
		return nil, status, &Failure{Code: code, HTTP: status, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	switch {
	case status == http.StatusProxyAuthRequired && c.routeKey != "":
		return fail("proxy_auth")
	case status == 429:
		return fail("rate_limit")
	case status >= 300 && status < 400:
		return fail("redirect")
	}
	limit := 2 << 20
	if status == http.StatusUnauthorized || status >= 500 {
		limit = 16 << 10
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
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
		if err == nil && credentials.Token != "" {
			if code := legacyAuthFailure(e.messageKey()); code != "" {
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
		key := e.messageKey()
		if code := legacyAuthFailure(key); credentials.Token != "" && code != "" {
			return fail(code)
		}
		switch key {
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
