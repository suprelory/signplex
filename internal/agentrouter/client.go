// Package agentrouter implements the login-triggered AgentRouter check-in protocol.
package agentrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
	"signplex/internal/routersession"
)

const (
	Kind        = "agentrouter"
	LoginPath   = "/api/user/login"
	ProfilePath = "/api/user/self"
	LogPath     = "/api/log/self/"
)

type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// ID is the identity established for these specific credentials by login or /self.
type Session struct {
	LoginAttempt int64               `json:"login_attempt,omitempty"`
	ID           int64               `json:"id,omitempty"`
	Cookies      routersession.State `json:"cookies,omitempty"`
	Bearer       string              `json:"bearer,omitempty"`
}

type Client struct {
	base    *url.URL
	http    *http.Client
	ua      func(context.Context) (string, error)
	now     func() time.Time
	proxied bool
	renew   func(context.Context) *outbound.Failure
	save    func(context.Context, Session) *outbound.Failure
}

func New(base string, route outbound.Route, ua func(context.Context) (string, error), now func() time.Time,
	renew func(context.Context) *outbound.Failure, save func(context.Context, Session) *outbound.Failure) *Client {
	u, _ := url.Parse(base)
	var rt http.RoundTripper
	if route.Transport != nil {
		rt = route.Transport
	}
	return &Client{base: u, http: outbound.NewHTTPClient(rt), ua: ua, now: now, proxied: route.Key != "", renew: renew, save: save}
}

func hasAuthCookie(cookies []*http.Cookie) bool {
	for _, cookie := range cookies {
		name := strings.ToLower(cookie.Name)
		if cookie.Value == "" || strings.Contains(name, "csrf") || strings.Contains(name, "xsrf") {
			continue
		}
		if name == "jwt" || strings.Contains(name, "session") || strings.Contains(name, "auth") || strings.Contains(name, "token") {
			return true
		}
	}
	return false
}

func (c *Client) CanRead(s Session, path string) bool {
	u, _ := url.Parse(c.base.String() + path)
	return s.Bearer != "" || hasAuthCookie(s.Cookies.Cookies(c.base, u, c.now()))
}

func (c *Client) hasSession(s Session) bool {
	return c.CanRead(s, ProfilePath) || c.CanRead(s, LogPath)
}

func integer(v any) (int64, bool) {
	var text string
	switch n := v.(type) {
	case json.Number:
		text = n.String()
	case string:
		text = n
	default:
		return 0, false
	}
	if text == "" || strings.HasPrefix(text, "+") {
		return 0, false
	}
	i, err := strconv.ParseInt(text, 10, 64)
	return i, err == nil
}

type response struct {
	sent                 bool
	http                 int
	root                 map[string]any
	cookies              []*http.Cookie
	canonicalLogRedirect bool
}

func interaction(root map[string]any, raw []byte, header http.Header) bool {
	if strings.EqualFold(header.Get("Cf-Mitigated"), "challenge") {
		return true
	}
	for _, path := range []string{"data.require_2fa", "data.requires_two_factor", "data.requires_2fa", "data.two_factor_required", "data.mfa_required", "data.captcha_required"} {
		if v, _ := checkinrule.Field(root, path); v == true {
			return true
		}
	}
	message, _ := root["message"].(string)
	message = strings.ToLower(message)
	if len(root) == 0 && bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		message = strings.ToLower(string(raw))
	}
	for _, mark := range []string{"captcha", "turnstile", "/cdn-cgi/challenge-platform", "cf-chl-", "acw_sc__v2", "验证码", "人机验证", "二步验证", "两步验证", "two-factor", "two factor", "2fa required"} {
		if strings.Contains(message, mark) {
			return true
		}
	}
	return false
}

// Only an explicit application-level rejection makes a password submission safe to repeat after rotation.
func rejectedPassword(root map[string]any) bool {
	if root["success"] != false {
		return false
	}
	for _, key := range []string{"code", "message_key", "message", "msg"} {
		text, _ := root[key].(string)
		switch strings.ToLower(strings.Trim(strings.TrimSpace(text), "。.!！")) {
		case "invalid_credentials", "invalid_password", "auth.invalid_credentials", "user.password_mismatch", "invalid password", "incorrect password", "invalid credentials", "invalid username or password", "incorrect username or password", "invalid username or password, or user is banned", "用户名或密码错误", "用户名或密码错误，或用户已被封禁", "账号或密码错误", "密码错误":
			return true
		}
	}
	return false
}

func privateAuthFailure(root map[string]any) string {
	if root["success"] != false {
		return ""
	}
	for _, key := range []string{"message_key", "message", "msg"} {
		text, _ := root[key].(string)
		m := strings.ToLower(text)
		switch {
		case m == "auth.user_id_not_provided" || strings.Contains(m, "new-api-user") && (strings.Contains(m, "not provided") || strings.Contains(m, "未提供") || strings.Contains(m, "required")):
			return "identity_unverified"
		case strings.HasPrefix(m, "auth.user_id_") || strings.Contains(m, "new-api-user") && (strings.Contains(m, "不匹配") || strings.Contains(m, "does not match")):
			return "identity_changed"
		case m == "auth.not_logged_in" || strings.Contains(m, "未登录") || strings.Contains(m, "登录已过期") || strings.Contains(m, "not logged in") || strings.Contains(m, "session expired"):
			return "session_expired"
		}
	}
	return ""
}

func (c *Client) request(ctx context.Context, path string, s *Session, expected int64, body []byte) (r response, failure *outbound.Failure) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, bytes.NewReader(body))
	if err != nil || !routersession.InScope(c.base, req.URL) {
		return r, &outbound.Failure{Code: "invalid_url"}
	}
	req.Header.Set("Origin", c.base.Scheme+"://"+c.base.Host)
	if s == nil {
		req.Header.Set("Referer", c.base.String()+"/login")
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Referer", c.base.String()+"/console")
		cookies := s.Cookies.Cookies(c.base, req.URL, c.now())
		switch {
		case hasAuthCookie(cookies):
			for _, cookie := range cookies {
				req.AddCookie(cookie)
			}
		case s.Bearer != "":
			req.Header.Set("Authorization", "Bearer "+s.Bearer)
		default:
			return r, &outbound.Failure{Code: "session_expired"}
		}
		routersession.SetUserID(req, expected)
	}
	if f := c.renew(ctx); f != nil {
		return r, f
	}
	r.sent = true
	resp, f := outbound.Send(c.http, c.ua, c.proxied, req)
	if f != nil {
		r.http = f.HTTP
		r.sent = f.Code != "settings_unavailable"
		return r, f
	}
	defer resp.Body.Close()
	r.http, r.cookies = resp.StatusCode, resp.Cookies()
	fail := func(code string) (response, *outbound.Failure) {
		return r, &outbound.Failure{Code: code, HTTP: r.http, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	if s != nil && len(s.Cookies) > 0 {
		changed, err := s.Cookies.Merge(c.base, req.URL, r.cookies, c.now())
		if err != nil {
			return fail("session_invalid")
		}
		if changed {
			if f := c.save(context.WithoutCancel(ctx), *s); f != nil {
				return fail(f.Code)
			}
		}
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return r, outbound.BodyReadFailure(req, resp, err)
	}
	if len(raw) > limit {
		return fail("response_too_large")
	}
	root, decodeErr := checkinrule.Decode(raw)
	r.root, _ = root.(map[string]any)
	privateFailure := ""
	if s != nil {
		privateFailure = privateAuthFailure(r.root)
	}
	switch {
	case r.http == 429:
		return fail("rate_limit")
	case r.http == 407 && c.proxied:
		return fail("proxy_auth")
	case outbound.TurnstilePage(raw):
		return r, outbound.TurnstileFailure(resp, true)
	case checkinrule.TurnstileError(r.root):
		return r, outbound.TurnstileFailure(resp, !checkinrule.TurnstileRejected(r.root))
	case r.http >= 500:
		return fail("remote_unavailable")
	case interaction(r.root, raw, resp.Header):
		return fail("interaction_required")
	case r.http >= 300 && r.http < 400:
		_, f := fail("redirect")
		r.canonicalLogRedirect, f.Detail = c.redirectTarget(req.URL, resp)
		return r, f
	case s == nil && (r.http/100 == 2 || r.http == 400 || r.http == 401 || r.http == 403 || r.http == 422) && rejectedPassword(r.root):
		return fail("password_rejected")
	case privateFailure != "" && (r.http/100 == 2 || r.http == 401 || r.http == 403):
		return fail(privateFailure)
	case s != nil && r.http == 401:
		return fail("session_expired")
	case r.http == 403:
		return fail("forbidden")
	case r.http == 404 || r.http == 405:
		return fail("endpoint_missing")
	case r.http/100 != 2:
		return fail("http_error")
	case decodeErr != nil || r.root == nil:
		return fail("invalid_response")
	case r.root["success"] != true:
		return fail("business_error")
	}
	return r, nil
}

type CheckinFlag string

const (
	CheckedIn          CheckinFlag = "login_receipt"
	notCheckedIn       CheckinFlag = "checked_in_false"
	missingCheckinFlag CheckinFlag = "checked_in_missing"
	invalidCheckinFlag CheckinFlag = "checked_in_invalid"
)

func readCheckinFlag(data map[string]any) CheckinFlag {
	value, exists := data["checked_in"]
	if !exists {
		return missingCheckinFlag
	}
	switch value {
	case true:
		return CheckedIn
	case false:
		return notCheckedIn
	default:
		return invalidCheckinFlag
	}
}

type Receipt struct {
	Unsent       bool
	CookieIssued bool
	Session      Session
	ID           int64
	Checked      CheckinFlag
	HTTP         int
}

func (c *Client) Login(ctx context.Context, creds Credentials) (Receipt, *outbound.Failure) {
	body, err := json.Marshal(creds)
	if err != nil {
		return Receipt{Unsent: true}, &outbound.Failure{Code: "invalid_credentials"}
	}
	r, f := c.request(ctx, LoginPath, nil, 0, body)
	out := Receipt{HTTP: r.http, Unsent: !r.sent, CookieIssued: len(r.cookies) > 0}
	if f != nil {
		return out, f
	}
	data, ok := r.root["data"].(map[string]any)
	if !ok {
		return out, &outbound.Failure{Code: "invalid_response", HTTP: r.http}
	}
	out.Checked = readCheckinFlag(data)
	if v, exists := data["id"]; exists && v != nil {
		id, valid := integer(v)
		if !valid || id <= 0 {
			return Receipt{HTTP: r.http}, &outbound.Failure{Code: "identity_unverified", HTTP: r.http}
		}
		out.ID = id
	}
	u, _ := url.Parse(c.base.String() + LoginPath)
	s := Session{ID: out.ID}
	_, cookieErr := s.Cookies.Merge(c.base, u, r.cookies, c.now())
	if cookieErr != nil || !c.hasSession(s) {
		s.Cookies = nil
		for _, key := range []string{"access_token", "token"} {
			t, _ := data[key].(string)
			if t != "" && len(t) <= 16384 && strings.IndexFunc(t, func(r rune) bool { return r <= 32 || r >= 127 }) < 0 {
				s.Bearer = t
				break
			}
		}
	}
	if c.hasSession(s) {
		out.Session = s
	}
	return out, nil
}

type Profile struct {
	ID    int64
	Quota *int64
	HTTP  int
}

func (c *Client) Profile(ctx context.Context, s *Session, expected int64) (Profile, *outbound.Failure) {
	r, f := c.request(ctx, ProfilePath, s, expected, nil)
	p := Profile{HTTP: r.http}
	if f != nil {
		return p, f
	}
	data, _ := r.root["data"].(map[string]any)
	id, ok := integer(data["id"])
	if !ok || id <= 0 {
		return p, &outbound.Failure{Code: "identity_unverified", HTTP: r.http}
	}
	if expected > 0 && expected != id {
		return p, &outbound.Failure{Code: "identity_changed", HTTP: r.http}
	}
	p.ID = id
	if n, ok := integer(data["quota"]); ok {
		p.Quota = &n
	}
	return p, nil
}
