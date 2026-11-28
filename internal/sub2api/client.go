package sub2api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"signplex/internal/outbound"
)

type Client struct {
	base    string
	http    *http.Client
	ua      func(context.Context) (string, error)
	proxied bool
}

func New(base string, route outbound.Route, ua func(context.Context) (string, error)) *Client {
	var transport http.RoundTripper
	if route.Transport != nil {
		transport = route.Transport
	}
	return &Client{base: base, http: outbound.NewHTTPClient(transport), ua: ua, proxied: route.Key != ""}
}

type Response struct {
	Data any
	HTTP int
}

func (c *Client) Request(ctx context.Context, method, path, token string, body []byte) (Response, *outbound.Failure) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return Response{}, &outbound.Failure{Code: "invalid_url"}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, f := outbound.Send(c.http, c.ua, c.proxied, req)
	if f != nil {
		return Response{HTTP: f.HTTP}, f
	}
	defer resp.Body.Close()
	r := Response{HTTP: resp.StatusCode}
	fail := func(code string) (Response, *outbound.Failure) {
		return r, &outbound.Failure{Code: code, HTTP: r.HTTP, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fail("network")
	}
	if len(raw) > limit {
		return fail("response_too_large")
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		r.Data, err = decode(raw)
	}
	switch {
	case strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge"):
		return fail("interaction_required")
	case r.HTTP == 401 || r.HTTP == 403:
		for _, key := range []string{"reason", "code"} {
			v, _ := field(r.Data, key)
			switch v {
			case "SESSION_BINDING_MISMATCH":
				return fail("session_binding")
			case "TOKEN_REVOKED", "USER_INACTIVE", "USER_NOT_ACTIVE", "USER_NOT_FOUND":
				return fail("session_revoked")
			case "REFRESH_TOKEN_INVALID", "REFRESH_TOKEN_EXPIRED", "REFRESH_TOKEN_REUSED":
				return fail("refresh_invalid")
			}
		}
		if r.HTTP == 401 {
			return fail("auth_invalid")
		}
		return fail("forbidden")
	case r.HTTP == 404:
		return fail("endpoint_missing")
	case r.HTTP == 407 && c.proxied:
		return fail("proxy_auth")
	case r.HTTP == 429:
		return fail("rate_limit")
	case r.HTTP >= 500:
		return fail("remote_unavailable")
	case r.HTTP >= 300 && r.HTTP < 400:
		return fail("redirect")
	case r.HTTP < 200 || r.HTTP >= 300:
		return fail("http_error")
	case err != nil:
		return fail("invalid_response")
	}
	return r, nil
}

type Tokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int64  `json:"expires_in"`
	Type      string `json:"token_type"`
}

func (c *Client) Refresh(ctx context.Context, token string) (Tokens, *outbound.Failure) {
	body, _ := json.Marshal(map[string]string{"refresh_token": token})
	r, f := c.Request(ctx, "POST", "/api/v1/auth/refresh", "", body)
	if f != nil {
		return Tokens{}, f
	}
	data, _ := field(r.Data, "data")
	b, _ := json.Marshal(data)
	var t Tokens
	if r.HTTP != 200 || !success(r) || json.Unmarshal(b, &t) != nil || !strings.EqualFold(t.Type, "Bearer") || !validToken(t.Access) || !validToken(t.Refresh) || t.ExpiresIn <= 0 || t.ExpiresIn > 253402300799-time.Now().Unix() {
		return Tokens{}, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	return t, nil
}
func validToken(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r <= 32 || r >= 127 }) < 0
}
func success(r Response) bool { v, _ := field(r.Data, "code"); return equal(v, json.Number("0")) }

type Status struct {
	Signed bool
	Field  string
	Value  json.RawMessage
	Day    string
	Reward *string
	HTTP   int
}

func (c Config) Status(r Response, day, startDay, endDay string) (Status, *outbound.Failure) {
	s := Status{HTTP: r.HTTP, Field: c.StatusRule.Field}
	fail := func(code string) (Status, *outbound.Failure) { return s, &outbound.Failure{Code: code, HTTP: r.HTTP} }
	if c.StatusSuccess != nil && c.StatusSuccess.Field != "" && !matches(r.Data, c.StatusSuccess) {
		s.Field = c.StatusSuccess.Field
		return fail("status_mapping")
	}
	if c.DateField != "" {
		d, _ := field(r.Data, c.DateField)
		if d != day {
			s.Field = c.DateField
			return fail("date_mismatch")
		}
		s.Day = day
	} else {
		if startDay != day || endDay != day {
			return fail("date_mismatch")
		}
		s.Day = day
	}
	v, _ := field(r.Data, c.StatusRule.Field)
	yes, _ := scalar(c.StatusRule.Signed)
	no, _ := scalar(c.StatusRule.Unsigned)
	switch {
	case equal(v, yes):
		s.Signed = true
		s.Value = c.StatusRule.Signed
		s.Reward = reward(r.Data, c.StatusRewardField)
	case equal(v, no):
		s.Value = c.StatusRule.Unsigned
	default:
		return fail("status_mapping")
	}
	return s, nil
}

type Receipt struct {
	Accepted, Duplicate bool
	Reward              *string
}

func (c Config) Receipt(r Response, f *outbound.Failure) Receipt {
	if (f == nil || r.HTTP == 409) && matches(r.Data, c.Duplicate) {
		return Receipt{Duplicate: true, Reward: reward(r.Data, c.RewardField)}
	}
	if f == nil && (c.SubmitSuccess == nil || c.SubmitSuccess.Field == "" || matches(r.Data, c.SubmitSuccess)) {
		return Receipt{Accepted: c.SubmitSuccess != nil && c.SubmitSuccess.Field != "", Reward: reward(r.Data, c.RewardField)}
	}
	return Receipt{}
}
func UserID(r Response) (int64, bool) {
	if !success(r) {
		return 0, false
	}
	id, _ := field(r.Data, "data.id")
	n, valid := id.(json.Number)
	if !valid {
		return 0, false
	}
	userID, err := n.Int64()
	return userID, err == nil && userID > 0
}
func Balance(r Response) (string, bool) {
	if !success(r) {
		return "", false
	}
	b, _ := field(r.Data, "data.balance")
	return decimal(b)
}
