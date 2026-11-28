package newapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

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
	quotaRates sync.Map // base URL (including deployment path) -> quotaRate
	rateLoads  singleflight.Group
}

type Credentials struct {
	Token  string `json:"-"`
	UserID int64
}

func New(transport http.RoundTripper, userAgent func(context.Context) (string, error)) *Client {
	return &Client{
		http: &http.Client{
			Transport:     transport,
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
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

type Failure struct {
	Code       string
	HTTP       int
	RetryAfter time.Duration
}

func (f *Failure) Error() string { return f.Code }
func (f *Failure) Temporary() bool {
	return f.Code == "network" || f.Code == "proxy_unavailable" || f.Code == "remote_unavailable" || f.Code == "rate_limit" || f.Code == "settings_unavailable"
}
func (f *Failure) NeedsAction() bool {
	switch f.Code {
	case "auth_invalid", "remote_user_id_required", "remote_user_id_invalid", "scope_denied", "proxy_auth", "feature_disabled", "interaction_required":
		return true
	}
	return false
}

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

// Old new-api releases return localized authentication errors without a code.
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

func after(header string) time.Duration {
	if n, err := strconv.ParseUint(header, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}
func (c *Client) request(ctx context.Context, method, url string, credentials Credentials, data any) (int, *Failure) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return 0, &Failure{Code: "invalid_url"}
	}
	userAgent, err := c.userAgent(ctx)
	if err != nil {
		return 0, &Failure{Code: "settings_unavailable"}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if credentials.Token != "" {
		req.Header.Set("Authorization", "Bearer "+credentials.Token)
		if credentials.UserID > 0 {
			req.Header.Set("New-Api-User", strconv.FormatInt(credentials.UserID, 10))
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, outbound.ErrAuth) {
			return http.StatusProxyAuthRequired, &Failure{Code: "proxy_auth", HTTP: http.StatusProxyAuthRequired}
		}
		if c.routeKey != "" {
			return 0, &Failure{Code: "proxy_unavailable"}
		}
		return 0, &Failure{Code: "network"}
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	fail := func(code string) (int, *Failure) {
		return status, &Failure{Code: code, HTTP: status, RetryAfter: after(resp.Header.Get("Retry-After"))}
	}
	switch {
	case status == http.StatusProxyAuthRequired && c.routeKey != "":
		return fail("proxy_auth")
	case status == 429:
		return fail("rate_limit")
	case status >= 500:
		return fail("remote_unavailable")
	case status == 401:
		var e envelope
		if credentials.Token != "" && json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&e) == nil {
			if code := legacyAuthFailure(e.messageKey()); code != "" {
				return fail(code)
			}
		}
		return fail("auth_invalid")
	case status >= 300 && status < 400:
		return fail("redirect")
	}
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fail("network")
	}
	if len(body) > limit {
		return fail("response_too_large")
	}
	var e envelope
	err = json.Unmarshal(body, &e)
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
		return fail("invalid_response")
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
		case "Turnstile token is empty", "Turnstile verification failed, please refresh and try again!":
			return fail("interaction_required")
		}
		return fail("business_error")
	}
	if err = json.Unmarshal(e.Data, data); err != nil {
		return fail("invalid_response")
	}
	return status, nil
}

type Flags struct {
	Enabled   bool `json:"checkin_enabled"`
	Turnstile bool `json:"turnstile_check"`
}

func (c *Client) Capabilities(ctx context.Context, base string) (Flags, *Failure) {
	var d struct {
		Enabled   *bool `json:"checkin_enabled"`
		Turnstile *bool `json:"turnstile_check"`
	}
	status, f := c.request(ctx, "GET", base+"/api/status", Credentials{}, &d)
	if f != nil {
		return Flags{}, f
	}
	if d.Enabled == nil || d.Turnstile == nil {
		return Flags{}, &Failure{Code: "invalid_response", HTTP: status}
	}
	return Flags{*d.Enabled, *d.Turnstile}, nil
}

type Record struct {
	Day    string `json:"checkin_date"`
	Reward *int64 `json:"quota_awarded"`
}
type Status struct {
	Today bool
	Match *Record
	HTTP  int
}

func (c *Client) Status(ctx context.Context, base string, credentials Credentials, day string) (Status, *Failure) {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return Status{}, &Failure{Code: "invalid_date"}
	}
	var d struct {
		Stats struct {
			Today   *bool     `json:"checked_in_today"`
			Records *[]Record `json:"records"`
		} `json:"stats"`
	}
	code, f := c.request(ctx, "GET", base+"/api/user/checkin?month="+t.Format("2006-01"), credentials, &d)
	if f != nil {
		return Status{}, f
	}
	if d.Stats.Today == nil || d.Stats.Records == nil {
		return Status{}, &Failure{Code: "invalid_response", HTTP: code}
	}
	s := Status{Today: *d.Stats.Today, HTTP: code}
	for _, r := range *d.Stats.Records {
		if _, err = time.Parse(time.DateOnly, r.Day); err != nil {
			return Status{}, &Failure{Code: "invalid_response", HTTP: code}
		}
		if r.Day == day {
			s.Match = &r
		}
	}
	return s, nil
}
func (c *Client) Submit(ctx context.Context, base string, credentials Credentials) (Record, int, *Failure) {
	var r Record
	code, f := c.request(ctx, "POST", base+"/api/user/checkin", credentials, &r)
	if f != nil {
		return r, code, f
	}
	if _, err := time.Parse(time.DateOnly, r.Day); err != nil || r.Reward == nil {
		return Record{}, code, &Failure{Code: "invalid_response", HTTP: code}
	}
	return r, code, nil
}
