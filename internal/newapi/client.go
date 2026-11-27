package newapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

type Client struct{ http *http.Client }

func New(transport http.RoundTripper) *Client {
	return &Client{&http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type Failure struct {
	Code       string
	HTTP       int
	RetryAfter time.Duration
}

func (f *Failure) Error() string { return f.Code }
func (f *Failure) Temporary() bool {
	return f.Code == "network" || f.Code == "remote_unavailable" || f.Code == "rate_limit"
}
func (f *Failure) NeedsAction() bool {
	switch f.Code {
	case "auth_invalid", "scope_denied", "feature_disabled", "interaction_required":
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

func after(header string) time.Duration {
	if n, err := strconv.ParseUint(header, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}
func (c *Client) request(ctx context.Context, method, url, token string, data any) (int, *Failure) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return 0, &Failure{Code: "invalid_url"}
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, &Failure{Code: "network"}
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	fail := func(code string) (int, *Failure) {
		return status, &Failure{Code: code, HTTP: status, RetryAfter: after(resp.Header.Get("Retry-After"))}
	}
	switch {
	case status == 429:
		return fail("rate_limit")
	case status >= 500:
		return fail("remote_unavailable")
	case status == 401:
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
		key := e.Key
		if key == "" {
			key = e.Message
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
	status, f := c.request(ctx, "GET", base+"/api/status", "", &d)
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

func (c *Client) Status(ctx context.Context, base, token, day string) (Status, *Failure) {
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
	code, f := c.request(ctx, "GET", base+"/api/user/checkin?month="+t.Format("2006-01"), token, &d)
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
func (c *Client) Submit(ctx context.Context, base, token string) (Record, int, *Failure) {
	var r Record
	code, f := c.request(ctx, "POST", base+"/api/user/checkin", token, &r)
	if f != nil {
		return r, code, f
	}
	if _, err := time.Parse(time.DateOnly, r.Day); err != nil || r.Reward == nil {
		return Record{}, code, &Failure{Code: "invalid_response", HTTP: code}
	}
	return r, code, nil
}
