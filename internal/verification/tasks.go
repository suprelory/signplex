package verification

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

	"signplex/internal/outbound"
)

const TaskTimeout = 90 * time.Second

type Challenge struct {
	PageURL string
	SiteKey string
	Action  string
	CData   string
}

// TaskClient uses fixed hosts for hosted providers and the saved address for
// Cloudflare Solver. Transport and timing can be replaced by tests.
type TaskClient struct {
	Transport    http.RoundTripper
	UserAgent    func(context.Context) (string, error)
	PollInterval time.Duration
	Timeout      time.Duration
}

type taskReply struct {
	ErrorID   *int   `json:"errorId"`
	ErrorCode string `json:"errorCode"`
	TaskID    string `json:"taskId"`
	Status    string `json:"status"`
	Solution  struct {
		Token     string `json:"token"`
		UserAgent string `json:"userAgent"`
	} `json:"solution"`
}

// Solve creates at most one task. check fences configuration before every request.
// No platform response text, key, task ID or solution is suitable for logging.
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
		return outbound.TurnstileToken{}, Outcome{Code: "invalid_task"}
	}
	if p.Provider == CloudflareSolver {
		var ok bool
		if p.BaseURL, ok = ParseBaseURL(p.BaseURL); !ok {
			return outbound.TurnstileToken{}, Outcome{Code: "invalid_url"}
		}
	}
	interval := c.PollInterval
	if interval <= 0 {
		interval = time.Second
		if p.Provider == SolverQ {
			interval = 3 * time.Second
		}
	}
	var created taskReply
	var o Outcome
	phase = "create"
	switch p.Provider {
	case PigeonW, CloudflareSolver:
		q := url.Values{"url": {challenge.PageURL}, "sitekey": {challenge.SiteKey}}
		if challenge.Action != "" {
			q.Set("action", challenge.Action)
		}
		if challenge.CData != "" {
			q.Set("cdata", challenge.CData)
		}
		if p.Provider == CloudflareSolver {
			// Without it the deployment's shorter default solve budget applies.
			q.Set("timeout", strconv.Itoa(min(max(int(timeout/time.Second), 10), 180)))
		}
		created, o = c.request(ctx, p, http.MethodGet, p.endpoint("/turnstile?"+q.Encode()), nil, check)
	case SolverQ:
		task := map[string]any{"type": "TurnstileTaskProxyless", "websiteURL": challenge.PageURL, "websiteKey": challenge.SiteKey}
		metadata := map[string]string{}
		if challenge.Action != "" {
			metadata["action"] = challenge.Action
		}
		if challenge.CData != "" {
			metadata["cdata"] = challenge.CData
		}
		if len(metadata) > 0 {
			task["metadata"] = metadata
		}
		created, o = c.request(ctx, p, http.MethodPost, p.endpoint("/createTask"), map[string]any{"clientKey": p.Key, "task": task}, check)
	default:
		return outbound.TurnstileToken{}, Outcome{Code: "unknown_provider"}
	}
	if o.Code != "ok" {
		return outbound.TurnstileToken{}, o
	}
	if created.ErrorID == nil || !validText(created.TaskID, 256) {
		return outbound.TurnstileToken{}, Outcome{Code: "invalid_response", HTTP: o.HTTP}
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	phase = "poll"
	for {
		select {
		case <-ctx.Done():
			return outbound.TurnstileToken{}, canceled(ctx)
		case <-timer.C:
		}
		var reply taskReply
		if p.Provider == SolverQ {
			reply, o = c.request(ctx, p, http.MethodPost, p.endpoint("/getTaskResult"), map[string]string{"clientKey": p.Key, "taskId": created.TaskID}, check)
		} else {
			reply, o = c.request(ctx, p, http.MethodGet, p.endpoint("/result?"+url.Values{"id": {created.TaskID}}.Encode()), nil, check)
		}
		if o.Code != "ok" {
			return outbound.TurnstileToken{}, o
		}
		switch reply.Status {
		case "ready":
			if reply.ErrorID == nil || !validText(reply.Solution.Token, 16<<10) || len(reply.Solution.UserAgent) > 1024 || strings.ContainsAny(reply.Solution.UserAgent, "\r\n\x00") {
				return outbound.TurnstileToken{}, Outcome{Code: "invalid_response", HTTP: o.HTTP}
			}
			return outbound.TurnstileToken{Value: reply.Solution.Token, UserAgent: reply.Solution.UserAgent}, o
		case "processing":
			if p.Provider != PigeonW && reply.ErrorID == nil {
				return outbound.TurnstileToken{}, Outcome{Code: "invalid_response", HTTP: o.HTTP}
			}
		default:
			return outbound.TurnstileToken{}, Outcome{Code: "invalid_response", HTTP: o.HTTP}
		}
		timer.Reset(interval)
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

func (c TaskClient) request(ctx context.Context, p Platform, method, endpoint string, body any, check func(context.Context) error) (taskReply, Outcome) {
	var reply taskReply
	if ctx.Err() != nil {
		return reply, canceled(ctx)
	}
	if check != nil && check(ctx) != nil {
		return reply, Outcome{Code: "config_changed"}
	}
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return reply, Outcome{Code: "invalid_task"}
	}
	// SolverQ takes its key in the body. An empty key sends no credential.
	if p.Provider != SolverQ && p.Key != "" {
		req.Header.Set("Authorization", "Bearer "+p.Key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, f := outbound.Send(outbound.NewHTTPClient(c.Transport), c.UserAgent, false, req)
	if f != nil {
		if ctx.Err() != nil {
			return reply, canceled(ctx)
		}
		return reply, Outcome{Code: f.Code, HTTP: f.HTTP, NetworkCause: f.Network.Cause}
	}
	defer resp.Body.Close()
	o := Outcome{Code: "ok", HTTP: resp.StatusCode}
	if resp.StatusCode/100 == 3 {
		o = responseFailure(p.Provider, resp.StatusCode, "")
		return reply, o
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &reply) != nil {
		o.Code = "invalid_response"
		if resp.StatusCode/100 != 2 {
			o = responseFailure(p.Provider, resp.StatusCode, "")
		}
		if err != nil {
			o.NetworkCause = outbound.BodyReadFailure(req, resp, err).Network.Cause
		}
		return reply, o
	}
	if resp.StatusCode/100 != 2 || reply.ErrorID != nil && *reply.ErrorID != 0 || reply.ErrorCode != "" {
		o = taskFailure(p.Provider, resp.StatusCode, reply.ErrorCode)
	}
	return reply, o
}

var pigeonWTaskErrors = map[string]string{
	"ERROR_WRONG_PAGEURL":       "invalid_task",
	"ERROR_WRONG_CAPTCHA_ID":    "task_not_found",
	"ERROR_PROXY_REQUIRED":      "proxy_required",
	"ERROR_CF_CLEARANCE_FAILED": "clearance_failed",
	"ERROR_TIMEOUT":             "platform_timeout",
}

func taskFailure(provider string, status int, code string) Outcome {
	if status == http.StatusTooManyRequests {
		return responseFailure(provider, status, code)
	}
	if provider == SolverQ && status == http.StatusOK && code == "ERROR_TASKID_INVALID" {
		return Outcome{Code: "task_expired", HTTP: status, UpstreamCode: code}
	}
	if provider == PigeonW && status == http.StatusOK {
		if result, ok := pigeonWTaskErrors[code]; ok {
			return Outcome{Code: result, HTTP: status, UpstreamCode: code}
		}
	}
	// Cloudflare Solver also uses this code for unknown paths, but with HTTP 404.
	if provider == CloudflareSolver && status == http.StatusOK && code == "ERROR_WRONG_PAGEURL" {
		return Outcome{Code: "invalid_task", HTTP: status, UpstreamCode: code}
	}
	o := Outcome{HTTP: status, UpstreamCode: code}
	switch code {
	case "ERROR_CAPTCHA_UNSOLVABLE":
		o.Code = "unsolvable"
	case "ERROR_WRONG_CAPTCHA_ID", "ERROR_TASK_NOT_FOUND":
		o.Code = "task_expired"
	case "ERROR_INVALID_TASK_DATA", "ERROR_TASK_NOT_SUPPORTED":
		o.Code = "invalid_task"
	default:
		return responseFailure(provider, status, code)
	}
	return o
}
