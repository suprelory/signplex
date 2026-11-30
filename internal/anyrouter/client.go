package anyrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"signplex/internal/acw"
	"signplex/internal/checkinrule"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/routersession"
)

type Client struct {
	base       *url.URL
	http       *http.Client
	ua         func(context.Context) (string, error)
	proxied    bool
	token      string
	protection routersession.State
	pinnedUA   string
	now        func() time.Time
	renew      func(context.Context) *outbound.Failure
}

func New(base string, route outbound.Route, credential Credential, ua func(context.Context) (string, error), now func() time.Time, renew func(context.Context) *outbound.Failure) *Client {
	u, _ := url.Parse(base) // normalized by the site service
	var transport http.RoundTripper
	if route.Transport != nil {
		transport = route.Transport
	}
	return &Client{base: u, http: outbound.NewHTTPClient(transport), proxied: route.Key != "", token: credential.Token, ua: ua, now: now, renew: renew}
}

func (c *Client) request(ctx context.Context, method, path string, id int64) (checkinrule.Response, *outbound.Failure) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.requestAttempt(ctx, method, path, id, 0)
}

func (c *Client) requestAttempt(ctx context.Context, method, path string, id int64, attempt int) (checkinrule.Response, *outbound.Failure) {
	var r checkinrule.Response
	if id <= 0 {
		return r, &outbound.Failure{Code: "remote_user_id_required"}
	}
	if c.token == "" {
		return r, &outbound.Failure{Code: "credential_unreadable"}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, nil)
	if err != nil || !routersession.InScope(c.base, req.URL) {
		return r, &outbound.Failure{Code: "invalid_url"}
	}
	if f := c.renew(ctx); f != nil {
		return r, f
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("New-Api-User", strconv.FormatInt(id, 10))
	for _, cookie := range c.protection.Cookies(c.base, req.URL, c.now()) {
		req.AddCookie(cookie)
	}
	req.Header.Set("Origin", c.base.Scheme+"://"+c.base.Host)
	req.Header.Set("Referer", c.base.String()+"/console")
	resp, f := outbound.Send(c.http, c.userAgent, c.proxied, req)
	if f != nil {
		r.HTTP = f.HTTP
		return r, f
	}
	c.pinnedUA = req.UserAgent()
	defer resp.Body.Close()
	r.HTTP = resp.StatusCode
	fail := func(code string) (checkinrule.Response, *outbound.Failure) {
		return r, &outbound.Failure{Code: code, HTTP: r.HTTP, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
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
	var shieldUpdates []*http.Cookie
	for _, cookie := range resp.Cookies() {
		if protectionCookie(cookie.Name) {
			shieldUpdates = append(shieldUpdates, cookie)
		}
	}
	if _, err := c.protection.Merge(c.base, req.URL, shieldUpdates, c.now()); err != nil {
		return fail("protection_invalid")
	}
	challenge := func(kind string) (checkinrule.Response, *outbound.Failure) {
		r, f := fail("interaction_required")
		f.Challenge, f.UncertainWrite = kind, method == http.MethodPost
		return r, f
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return r, outbound.BodyReadFailure(req, resp, err)
	}
	if len(raw) > limit {
		return fail("response_too_large")
	}
	if outbound.TurnstilePage(raw) {
		return r, outbound.TurnstileFailure(resp, true)
	}
	if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") {
		return challenge("cloudflare")
	}
	r.Data, err = checkinrule.Decode(raw)
	if checkinrule.TurnstileError(r.Data) {
		success, _ := checkinrule.Field(r.Data, "success")
		return r, outbound.TurnstileFailure(resp, success == true || !checkinrule.TurnstileRejected(r.Data))
	}
	if err != nil {
		if kind := challengePage(raw); kind != "" {
			if kind == "acw_sc__v2" && method == http.MethodGet && attempt < 2 && (r.HTTP/100 == 2 || r.HTTP == 403) {
				if answer := acw.Solve(raw); answer != "" {
					if _, err := c.protection.Merge(c.base, req.URL, []*http.Cookie{{Name: "acw_sc__v2", Value: answer, Path: "/", MaxAge: 3600}}, c.now()); err != nil {
						return fail("protection_invalid")
					}
					resp.Body.Close()
					return c.requestAttempt(ctx, method, path, id, attempt+1)
				}
			}
			return challenge(kind)
		}
	}
	key := textAt(r.Data, "message_key")
	if key == "" {
		key = textAt(r.Data, "message")
	}
	if code := authFailure(key); code != "" {
		return fail(code)
	}
	switch {
	case r.HTTP == 401:
		return fail("auth_invalid")
	case r.HTTP == 403:
		if textAt(r.Data, "code") == "access_token_scope_denied" {
			return fail("scope_denied")
		}
		return fail("forbidden")
	case r.HTTP < 200 || r.HTTP >= 300:
		return fail("http_error")
	case err != nil:
		return fail("invalid_response")
	}
	success, _ := checkinrule.Field(r.Data, "success")
	if success == false {
		switch key {
		case "already checked in today":
			return fail("duplicate")
		case "check-in feature is not enabled":
			return fail("feature_disabled")
		default:
			return fail("business_error")
		}
	}
	if success != true {
		return fail("invalid_response")
	}
	return r, nil
}

func textAt(data any, path string) string {
	v, _ := checkinrule.Field(data, path)
	s, _ := v.(string)
	return strings.ToLower(strings.TrimSpace(s))
}

func authFailure(key string) string {
	switch key {
	case "auth.access_token_invalid":
		return "auth_invalid"
	case "auth.user_id_not_provided":
		return "remote_user_id_required"
	case "auth.user_id_format_error", "auth.user_id_mismatch":
		return "remote_user_id_invalid"
	}
	return ""
}

type Profile struct {
	ID    int64
	Quota *int64
	HTTP  int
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

func (c *Client) Profile(ctx context.Context, id int64) (Profile, *outbound.Failure) {
	r, f := c.request(ctx, http.MethodGet, ProfilePath, id)
	p := Profile{HTTP: r.HTTP}
	if f != nil {
		return p, f
	}
	actual := integer(r.Data, "data.id")
	if actual == nil || *actual <= 0 {
		return p, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	if *actual != id {
		return p, &outbound.Failure{Code: "identity_changed", HTTP: r.HTTP}
	}
	p.ID, p.Quota = *actual, integer(r.Data, "data.quota")
	return p, nil
}

func (c *Client) Status(ctx context.Context, id int64, day string, loc *time.Location) (checkinrule.Status, *outbound.Failure) {
	path := QueryPath(day)
	if path == "" {
		return checkinrule.Status{}, &outbound.Failure{Code: "invalid_date"}
	}
	start := c.now().In(loc).Format(time.DateOnly)
	r, f := c.request(ctx, http.MethodGet, path, id)
	state := checkinrule.Status{HTTP: r.HTTP, Field: "data.stats.checked_in_today"}
	if f != nil {
		return state, f
	}
	data, _ := checkinrule.Field(r.Data, "data")
	raw, err := json.Marshal(data)
	if err != nil {
		return state, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	current := start == day && c.now().In(loc).Format(time.DateOnly) == day
	parsed, err := newapi.ParseStatus(raw, day, current)
	if err != nil || !parsed.Monthly {
		return state, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	if parsed.Match == nil && current && parsed.Today {
		return state, &outbound.Failure{Code: "date_mismatch", HTTP: r.HTTP}
	}
	state.Day, state.Signed = day, parsed.Match != nil
	state.Value = json.RawMessage(strconv.FormatBool(parsed.Today))
	if parsed.Match != nil {
		state.Field, state.Value = "data.stats.records[].checkin_date", nil
		if parsed.Match.Reward != nil {
			value := strconv.FormatInt(*parsed.Match.Reward, 10)
			state.Reward = &value
		}
	}
	return state, nil
}

type ReceiptOutcome string

const (
	Accepted  ReceiptOutcome = "accepted"
	Duplicate ReceiptOutcome = "duplicate"
)

type Receipt struct {
	Outcome ReceiptOutcome
	Day     string
	Reward  *string
	HTTP    int
}

func (c *Client) Submit(ctx context.Context, id int64) (Receipt, *outbound.Failure) {
	r, f := c.request(ctx, http.MethodPost, CheckinPath, id)
	receipt := Receipt{HTTP: r.HTTP}
	if f != nil {
		if f.Code == "duplicate" {
			receipt.Outcome = Duplicate
			return receipt, nil
		}
		return receipt, f
	}
	value, _ := checkinrule.Field(r.Data, "data.checkin_date")
	day, ok := value.(string)
	reward := integer(r.Data, "data.quota_awarded")
	if _, err := time.Parse(time.DateOnly, day); !ok || err != nil || reward == nil {
		return receipt, &outbound.Failure{Code: "invalid_response", HTTP: r.HTTP}
	}
	receipt.Outcome, receipt.Day = Accepted, day
	amount := strconv.FormatInt(*reward, 10)
	receipt.Reward = &amount
	return receipt, nil
}
