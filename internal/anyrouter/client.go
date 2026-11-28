package anyrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
)

type Client struct {
	base    *url.URL
	http    *http.Client
	ua      func(context.Context) (string, error)
	proxied bool
	state   State
	now     func() time.Time
	// Renew the operation lease before each request. Save any rotation on receipt of
	// headers, even when the body is truncated or the server rejects the request.
	renew   func(context.Context) *outbound.Failure
	save    func(context.Context, State) *outbound.Failure
	secrets map[string]bool
}

func New(base string, route outbound.Route, state State, ua func(context.Context) (string, error), now func() time.Time, renew func(context.Context) *outbound.Failure, save func(context.Context, State) *outbound.Failure) *Client {
	u, _ := url.Parse(base) // normalized by the site service
	var rt http.RoundTripper
	if route.Transport != nil {
		rt = route.Transport
	}
	c := &Client{base: u, http: outbound.NewHTTPClient(rt), proxied: route.Key != "", state: state, ua: ua, now: now, renew: renew, save: save, secrets: map[string]bool{}}
	for _, e := range state {
		c.secrets[e.Value] = true
	}
	return c
}

func (c *Client) safeReward(data any, path string, value *string) *string {
	if value == nil {
		return nil
	}
	if v, _ := checkinrule.Field(data, path); v != nil {
		if _, number := v.(json.Number); number {
			return value
		}
	}
	for secret := range c.secrets {
		if secret != "" && (*value == secret || len(secret) >= 4 && strings.Contains(*value, secret)) {
			return nil
		}
	}
	return value
}

func (c *Client) request(ctx context.Context, method, path string, id int64, body []byte) (checkinrule.Response, *outbound.Failure) {
	var r checkinrule.Response
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, bytes.NewReader(body))
	if err != nil || !inScope(c.base, req.URL) {
		return r, &outbound.Failure{Code: "invalid_url"}
	}
	if f := c.renew(ctx); f != nil {
		return r, f
	}
	cookies := c.state.Cookies(c.base, req.URL, c.now())
	if len(cookies) == 0 {
		return r, &outbound.Failure{Code: "cookie_missing"}
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Origin", c.base.Scheme+"://"+c.base.Host)
	req.Header.Set("Referer", c.base.String()+"/console")
	if method == http.MethodPost {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if id > 0 {
		for _, key := range []string{"New-API-User", "Veloera-User", "voapi-user", "User-id", "Rix-Api-User", "neo-api-user"} {
			req.Header.Set(key, strconv.FormatInt(id, 10))
		}
	}
	resp, f := outbound.Send(c.http, c.ua, c.proxied, req)
	if f != nil {
		r.HTTP = f.HTTP
		return r, f
	}
	defer resp.Body.Close()
	r.HTTP = resp.StatusCode
	fail := func(code string) (checkinrule.Response, *outbound.Failure) {
		return r, &outbound.Failure{Code: code, HTTP: r.HTTP, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	updates := resp.Cookies()
	for _, e := range updates {
		c.secrets[e.Value] = true
	}
	changed, err := c.state.Merge(c.base, req.URL, updates, c.now())
	if err != nil {
		return fail("session_invalid")
	}
	if changed {
		if f = c.save(context.WithoutCancel(ctx), c.state); f != nil {
			return fail(f.Code)
		}
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fail("network")
	}
	if len(raw) > limit {
		return fail("response_too_large")
	}
	r.Data, err = checkinrule.Decode(raw)
	if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") || err != nil && challengePage(raw) {
		return fail("interaction_required")
	}
	switch {
	case r.HTTP == 429:
		return fail("rate_limit")
	case r.HTTP >= 500:
		return fail("remote_unavailable")
	case r.HTTP >= 300 && r.HTTP < 400:
		return fail("redirect")
	case r.HTTP == 407 && c.proxied:
		return fail("proxy_auth")
	}
	for _, key := range []string{"message_key", "message", "msg", "error.message"} {
		if code := authFailure(textAt(r.Data, key)); code != "" {
			return fail(code)
		}
	}
	switch {
	case r.HTTP == 401:
		return fail("auth_invalid")
	case r.HTTP == 403:
		return fail("forbidden")
	case method == http.MethodPost && missingRoute(resp, req.URL.Path, path, raw, r.Data):
		return fail("endpoint_missing")
	case r.HTTP < 200 || r.HTTP >= 300:
		return fail("http_error")
	case err != nil:
		return fail("invalid_response")
	}
	return r, nil
}

func textAt(data any, path string) string {
	v, _ := checkinrule.Field(data, path)
	s, _ := v.(string)
	return strings.ToLower(strings.TrimSpace(s))
}

func challengePage(raw []byte) bool {
	s := strings.ToLower(strings.TrimSpace(string(raw)))
	return strings.HasPrefix(s, "<") && (strings.Contains(s, "/cdn-cgi/challenge-platform") || strings.Contains(s, "cf-chl-") || strings.Contains(s, "turnstile") || strings.Contains(s, "captcha") || strings.Contains(s, "acw_sc__v2"))
}

func authFailure(s string) string {
	switch {
	case s == "auth.user_id_not_provided", strings.Contains(s, "new-api-user") && (strings.Contains(s, "未提供") || strings.Contains(s, "not provided") || strings.Contains(s, "required") || strings.Contains(s, "missing")):
		return "remote_user_id_required"
	case strings.HasPrefix(s, "auth.user_id_"), strings.Contains(s, "new-api-user") && (strings.Contains(s, "不匹配") || strings.Contains(s, "does not match") || strings.Contains(s, "格式")):
		return "remote_user_id_invalid"
	case s == "auth.not_logged_in", strings.Contains(s, "not logged in"), strings.Contains(s, "session expired"), strings.Contains(s, "未登录"), strings.Contains(s, "未登入"), strings.Contains(s, "登录失效"), strings.Contains(s, "登录已过期"):
		return "auth_invalid"
	}
	return ""
}

func missingRoute(resp *http.Response, fullPath, endpoint string, body []byte, data any) bool {
	if resp.StatusCode == http.StatusMethodNotAllowed {
		allowed := false
		for _, method := range strings.Split(strings.Join(resp.Header.Values("Allow"), ","), ",") {
			switch strings.ToUpper(strings.TrimSpace(method)) {
			case "POST", "*":
				return false
			case "GET", "HEAD", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "CONNECT":
				allowed = true
			default:
				return false
			}
		}
		return allowed
	}
	if resp.StatusCode != http.StatusNotFound {
		return false
	}
	missing := func(s string) bool {
		switch s {
		case "route not found", "endpoint not found", "route_not_found", "endpoint_not_found":
			return true
		}
		for _, path := range []string{strings.ToLower(fullPath), endpoint} {
			if s == "cannot post "+path || s == "invalid url (post "+path+")" {
				return true
			}
		}
		return false
	}
	if data == nil {
		s := strings.ToLower(strings.TrimSpace(string(body)))
		return s == "404 page not found" || missing(s)
	}
	for _, key := range []string{"code", "message", "msg", "error.code", "error.message"} {
		if missing(textAt(data, key)) {
			return true
		}
	}
	return false
}

func successful(root any) bool {
	obj, ok := root.(map[string]any)
	if !ok {
		return false
	}
	seen := false
	for key, want := range map[string]any{"success": true, "ret": json.Number("1"), "code": json.Number("0")} {
		if value, exists := obj[key]; exists {
			if !checkinrule.Equal(value, want) {
				return false
			}
			seen = true
		}
	}
	return seen
}

type Profile struct {
	ID          int64
	Quota, Used *int64
	HTTP        int
}

func integer(root any, path string) *int64 {
	v, _ := checkinrule.Field(root, path)
	n, ok := v.(json.Number)
	if !ok {
		return nil
	}
	i, err := n.Int64()
	if err != nil {
		return nil
	}
	return &i
}

func (c *Client) Profile(ctx context.Context, expected int64) (Profile, *outbound.Failure) {
	id := expected
	r, f := c.request(ctx, http.MethodGet, ProfilePath, id, nil)
	if id == 0 && f != nil && f.Code == "remote_user_id_required" {
		u, _ := url.Parse(c.base.String() + ProfilePath)
		id = candidateID(c.state.Cookies(c.base, u, c.now()))
		if id > 0 {
			r, f = c.request(ctx, http.MethodGet, ProfilePath, id, nil)
		}
	}
	p := Profile{HTTP: r.HTTP}
	if f != nil {
		return p, f
	}
	actual := integer(r.Data, "data.id")
	if actual == nil {
		// Some deployments serialize the account ID as a decimal string.
		idText, _ := checkinrule.Field(r.Data, "data.id")
		if value, ok := idText.(string); ok {
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				actual = &n
			}
		}
	}
	if !successful(r.Data) || actual == nil || *actual <= 0 {
		return p, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	if id > 0 && *actual != id {
		return p, &outbound.Failure{Code: "identity_changed", HTTP: r.HTTP}
	}
	p.ID, p.Quota, p.Used = *actual, integer(r.Data, "data.quota"), integer(r.Data, "data.used_quota")
	return p, nil
}

func (c *Client) Status(ctx context.Context, id int64, cfg Config, day string, loc *time.Location) (checkinrule.Status, *outbound.Failure) {
	if id <= 0 {
		return checkinrule.Status{}, &outbound.Failure{Code: "remote_user_id_required"}
	}
	if cfg.StatusPath == "" || cfg.StatusRule == nil {
		return checkinrule.Status{}, &outbound.Failure{Code: "status_mapping"}
	}
	start := c.now().In(loc).Format(time.DateOnly)
	r, f := c.request(ctx, http.MethodGet, checkinrule.StatusPath(cfg.StatusPath, day), id, nil)
	if f != nil {
		return checkinrule.Status{HTTP: r.HTTP}, f
	}
	state, f := cfg.StatusRule.Read(r, cfg.StatusSuccess, cfg.DateField, cfg.StatusRewardField, day, start, c.now().In(loc).Format(time.DateOnly))
	state.Reward = c.safeReward(r.Data, cfg.StatusRewardField, state.Reward)
	return state, f
}

type Receipt struct {
	Accepted, Duplicate bool
	Reward              *string
	HTTP                int
}

var duplicateReply = regexp.MustCompile(`^(?:(?:you(?: have|'ve) )?already (?:been )?(?:checked|signed)[ -]in(?: (?:for )?today)?|(?:(?:您|你)?(?:今日|今天)?(?:已|已经)(?:完成)?签到(?:过)?(?:了)?)(?:[，,。 ]*(?:请勿重复签到|无法重复签到))?)[。！!. ]*$`)
var negativeReply = regexp.MustCompile(`(?:未|没有|没)(?:进行|完成|曾)?签到|\b(?:not|never|haven't|hasn't|didn't) (?:yet |already )?(?:checked|signed)[ -]in\b`)

func receiptMessage(data any) (duplicate, negative bool) {
	for _, key := range []string{"message", "msg", "error.message"} {
		s := textAt(data, key)
		duplicate = duplicate || duplicateReply.MatchString(s)
		negative = negative || negativeReply.MatchString(s)
	}
	return
}

func (c *Client) Submit(ctx context.Context, id int64, path, rewardField string) (Receipt, *outbound.Failure) {
	if id <= 0 {
		return Receipt{}, &outbound.Failure{Code: "remote_user_id_required"}
	}
	var body []byte
	switch path {
	case PrimaryPath:
		body = []byte("{}")
	case FallbackPath:
	default:
		return Receipt{}, &outbound.Failure{Code: "invalid_url"}
	}
	r, f := c.request(ctx, http.MethodPost, path, id, body)
	receipt := Receipt{HTTP: r.HTTP}
	repeated, negative := receiptMessage(r.Data)
	if (f == nil || r.HTTP == 409 && f.Code == "http_error") && repeated && !negative {
		receipt.Duplicate = true
	} else if f != nil {
		return receipt, f
	} else if !negative && successful(r.Data) {
		receipt.Accepted = true
	} else {
		return receipt, &outbound.Failure{Code: "submit_unconfirmed", HTTP: r.HTTP}
	}
	receipt.Reward = c.safeReward(r.Data, rewardField, checkinrule.Reward(r.Data, rewardField))
	return receipt, nil
}
