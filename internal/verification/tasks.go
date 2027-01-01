package verification

import (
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
)

const TaskTimeout = 90 * time.Second

// Reserve one HTTP timeout each for creation and the first status request.
const maxPollSeconds = int((TaskTimeout - 2*outbound.HTTPTimeout) / time.Second)

type Challenge struct {
	PageURL string
	SiteKey string
	Action  string
	CData   string
}

type TaskClient struct {
	Transport    http.RoundTripper
	UserAgent    func(context.Context) (string, error)
	PollInterval time.Duration
	Timeout      time.Duration
}

func textField(root any, field string) string {
	v, _ := checkinrule.Field(root, field)
	s, _ := v.(string)
	return s
}

// Solve creates at most one task and fences every outbound request. Never
// persist the remote ID, challenge data, solution or upstream response text.
func (c TaskClient) Solve(ctx context.Context, p Platform, challenge Challenge, check func(context.Context) error) (token outbound.TurnstileToken, outcome Outcome) {
	phase := "validate"
	defer func() { outcome.Phase = phase }()
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TaskTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u, err := url.Parse(challenge.PageURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" || !validText(challenge.SiteKey, 256) {
		return token, Outcome{Code: "invalid_task"}
	}
	var ok bool
	if p.BaseURL, ok = ParseBaseURL(p.BaseURL); !ok {
		return token, Outcome{Code: "invalid_url"}
	}
	cfg := p.Config
	if cfg == nil {
		return token, Outcome{Code: "invalid_task"}
	}
	interval := c.PollInterval
	if interval <= 0 {
		interval = time.Duration(cfg.Interval) * time.Second
	}
	phase = "create"
	root, o := c.request(ctx, p, cfg.Create, phase, map[string]string{
		"page_url": challenge.PageURL, "site_key": challenge.SiteKey, "action": challenge.Action, "cdata": challenge.CData,
		"timeout": strconv.Itoa(min(max(int(timeout/time.Second), 10), 180)),
	}, check)
	if o.Code != "ok" {
		return token, o
	}
	id, _ := checkinrule.Field(root, cfg.TaskIDField)
	taskID, _ := id.(string)
	if num, ok := id.(json.Number); ok {
		taskID = num.String()
	}
	if !validText(taskID, 256) {
		return token, Outcome{Code: "invalid_response", HTTP: o.HTTP}
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	phase = "poll"
	for {
		select {
		case <-ctx.Done():
			return token, canceled(ctx)
		case <-timer.C:
		}
		root, o = c.request(ctx, p, cfg.Poll, phase, map[string]string{"task_id": taskID}, check)
		if o.Code != "ok" {
			return token, o
		}
		switch textField(root, cfg.StatusField) {
		case cfg.Ready:
			value := textField(root, cfg.ResultField)
			ua := textField(root, cfg.UserAgentField)
			if !validText(value, 16<<10) || len(ua) > 1024 || strings.ContainsAny(ua, "\r\n\x00") {
				return token, Outcome{Code: "invalid_response", HTTP: o.HTTP}
			}
			return outbound.TurnstileToken{Value: value, UserAgent: ua}, o
		case cfg.Pending:
			timer.Reset(interval)
		default:
			return token, Outcome{Code: "invalid_response", HTTP: o.HTTP}
		}
	}
}

func validText(value string, limit int) bool {
	return value != "" && len(value) <= limit && strings.IndexFunc(value, func(r rune) bool { return r <= 32 || r >= 127 }) < 0
}

func canceled(ctx context.Context) Outcome {
	if ctx.Err() == context.DeadlineExceeded {
		return Outcome{Code: "timeout"}
	}
	return Outcome{Code: "canceled"}
}

func (c TaskClient) request(ctx context.Context, p Platform, e Endpoint, phase string, values map[string]string, check func(context.Context) error) (any, Outcome) {
	if ctx.Err() != nil {
		return nil, canceled(ctx)
	}
	if check != nil && check(ctx) != nil {
		return nil, Outcome{Code: "config_changed"}
	}
	req, err := e.prepare(ctx, p, values)
	if err != nil {
		return nil, Outcome{Code: "invalid_task"}
	}
	resp, f := outbound.Send(outbound.NewHTTPClient(c.Transport), c.UserAgent, false, req)
	if f != nil {
		if ctx.Err() != nil {
			return nil, canceled(ctx)
		}
		return nil, Outcome{Code: f.Code, HTTP: f.HTTP, NetworkCause: f.Network.Cause}
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	cfg := p.Config
	if status/100 == 2 && e.ExpectedHTTP != 0 && status != e.ExpectedHTTP {
		return nil, Outcome{Code: "invalid_response", HTTP: status}
	}
	if status/100 == 3 {
		return nil, cfg.failure(status, "")
	}
	limit := int64(64 << 10)
	if phase == "balance" {
		limit = 32 << 10
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		o := Outcome{HTTP: status, Code: "invalid_response"}
		if status/100 != 2 {
			o = cfg.failure(status, "")
		} else if phase == "balance" {
			o.Code = "response_too_large"
		}
		if err != nil {
			o.NetworkCause = outbound.BodyReadFailure(req, resp, err).Network.Cause
		}
		return nil, o
	}
	o := Outcome{HTTP: status, Code: "ok"}
	if phase == "health" && len(body) == 0 && e.Success == nil && status/100 == 2 {
		return nil, o
	}
	root, err := checkinrule.Decode(body)
	if err != nil {
		if status/100 != 2 {
			return nil, cfg.failure(status, "")
		}
		return nil, Outcome{HTTP: status, Code: "invalid_response"}
	}
	code := cfg.errorCode(root, status)
	if status/100 != 2 {
		return nil, cfg.failure(status, code)
	}
	// A read-only proof may deliberately match a known "not found" result.
	matched := checkinrule.Matches(root, e.Success)
	if phase == "auth" && matched && e.Success.Field == cfg.ErrorField {
		return root, o
	}
	if code != "" {
		return nil, cfg.failure(status, code)
	}
	if e.Success != nil && !matched {
		_, exists := checkinrule.Field(root, e.Success.Field)
		if !exists && phase == "poll" && cfg.AllowPendingWithoutSuccess && textField(root, cfg.StatusField) == cfg.Pending {
			return root, o
		}
		if exists && phase != "health" && phase != "auth" {
			return nil, cfg.failure(status, "")
		}
		return nil, Outcome{HTTP: status, Code: "invalid_response"}
	}
	return root, o
}
