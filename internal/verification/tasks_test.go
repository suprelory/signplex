package verification

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"signplex/internal/verification/verificationtest"
)

const (
	PigeonW          = verificationtest.PigeonW
	CloudflareSolver = verificationtest.CloudflareSolver
	SolverQ          = verificationtest.SolverQ
)

type taskTransport func(*http.Request) (*http.Response, error)

func (f taskTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func taskUA(context.Context) (string, error) { return "configured-UA", nil }

func testPlatform(t *testing.T, id, key string, address ...string) Platform {
	t.Helper()
	var seeds []struct {
		Provider string `json:"provider"`
		Platform
	}
	if err := json.Unmarshal([]byte(verificationtest.Fixtures), &seeds); err != nil {
		t.Fatal(err)
	}
	for _, p := range seeds {
		if p.Provider != id {
			continue
		}
		if err := p.Config.Validate(); err != nil {
			t.Fatal(err)
		}
		p.Key = key
		if len(address) > 0 {
			p.BaseURL = address[0]
		}
		return p.Platform
	}
	t.Fatal("missing test configuration")
	return Platform{}
}

func TestTaskProtocolsAndPolling(t *testing.T) {
	for _, provider := range []string{PigeonW, SolverQ} {
		t.Run(provider, func(t *testing.T) {
			calls, checks := 0, 0
			c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond}
			c.Transport = taskTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.UserAgent() != "configured-UA" || r.Header.Get("Cookie") != "" {
					t.Fatal("unexpected headers")
				}
				if provider == PigeonW {
					if r.URL.Host != "cloudflare.pigeonw.com" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer provider-key" {
						t.Fatal("wrong PigeonW contract")
					}
					if calls == 1 {
						q := r.URL.Query()
						if r.URL.Path != "/turnstile" || q.Get("url") != "https://site.example/prefix/" || q.Get("sitekey") != "0x4-test" || q.Get("action") != "checkin" || q.Get("cdata") != "data" {
							t.Fatal("wrong task")
						}
					} else if r.URL.Path != "/result" || r.URL.Query().Get("id") != "task-id" {
						t.Fatal("wrong poll")
					}
				} else {
					if r.URL.Host != "solver.000.moe" || r.Method != "POST" || r.Header.Get("Authorization") != "" {
						t.Fatal("wrong SolverQ contract")
					}
					var b map[string]any
					if json.NewDecoder(r.Body).Decode(&b) != nil || b["clientKey"] != "provider-key" {
						t.Fatal("wrong clientKey")
					}
					if calls == 1 {
						task := b["task"].(map[string]any)
						metadata := task["metadata"].(map[string]any)
						if r.URL.Path != "/createTask" || task["type"] != "TurnstileTaskProxyless" || task["websiteURL"] != "https://site.example/prefix/" || task["websiteKey"] != "0x4-test" || metadata["action"] != "checkin" || metadata["cdata"] != "data" {
							t.Fatal("wrong task")
						}
					} else if r.URL.Path != "/getTaskResult" || b["taskId"] != "task-id" {
						t.Fatal("wrong poll")
					}
				}
				switch calls {
				case 1:
					return reply(200, `{"errorId":0,"taskId":"task-id"}`)
				case 2:
					if provider == PigeonW {
						return reply(200, `{"status":"processing"}`)
					}
					return reply(200, `{"errorId":0,"status":"processing"}`)
				default:
					if provider == PigeonW {
						return reply(200, `{"errorId":0,"status":"ready","solution":{"token":"solved-token"},"elapsed_time":7.12,"billing_units":1}`)
					}
					return reply(200, `{"errorId":0,"status":"ready","solution":{"token":"solved-token","userAgent":"solver-UA"}}`)
				}
			})
			token, o := c.Solve(t.Context(), testPlatform(t, provider, "provider-key"), Challenge{PageURL: "https://site.example/prefix/", SiteKey: "0x4-test", Action: "checkin", CData: "data"}, func(context.Context) error { checks++; return nil })
			wantUA := ""
			if provider == SolverQ {
				wantUA = "solver-UA"
			}
			if o.Code != "ok" || token.Value != "solved-token" || token.UserAgent != wantUA || calls != 3 || checks != calls {
				t.Fatal("task protocol failed", o, calls, checks)
			}
		})
	}
}

func TestTaskFailuresAreBoundedAndSanitized(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
		poll             bool
	}{
		{"quota", `{"errorId":1,"errorCode":"ERROR_ZERO_BALANCE","errorDescription":"secret"}`, "insufficient_balance", 402, false},
		{"unknown error", `{"errorId":1,"errorCode":"secret-key","errorDescription":"secret-token"}`, "business_error", 200, false},
		{"missing id", `{"errorId":0}`, "invalid_response", 200, false},
		{"missing error marker", `{"taskId":"task-id"}`, "invalid_response", 200, false},
		{"redirect", `{}`, "redirect", 302, false},
		{"rate limit", `{}`, "rate_limit", 429, false},
		{"unknown limit", `{"errorCode":"secret-key","errorDescription":"secret"}`, "rate_limit", 429, true},
		{"unrelated error on 429", `{"errorCode":"ERROR_CAPTCHA_UNSOLVABLE"}`, "rate_limit", 429, false},
		{"malformed limit", `{"errorCode":"ERROR_RATE_LIMIT"`, "rate_limit", 429, false},
		{"oversized limit", `{"errorCode":"ERROR_DAILY_LIMIT"}` + strings.Repeat(" ", 64<<10), "rate_limit", 429, false},
		{"unsolvable", `{"errorId":1,"errorCode":"ERROR_CAPTCHA_UNSOLVABLE"}`, "unsolvable", 200, true},
		{"empty token", `{"errorId":0,"status":"ready","solution":{"token":""}}`, "invalid_response", 200, true},
		{"unsafe ua", `{"errorId":0,"status":"ready","solution":{"token":"token","userAgent":"bad\r\nheader"}}`, "invalid_response", 200, true},
		{"unknown state", `{"errorId":0,"status":"pending"}`, "invalid_response", 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond, Transport: taskTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.poll && calls == 1 {
					return reply(200, `{"errorId":0,"taskId":"task-id"}`)
				}
				return reply(tc.status, tc.body)
			})}
			token, o := c.Solve(t.Context(), testPlatform(t, PigeonW, "key"), Challenge{PageURL: "https://site.example/", SiteKey: "0x4-test"}, nil)
			wantCalls := 1
			phase := "create"
			if tc.poll {
				wantCalls++
				phase = "poll"
			}
			if token.Value != "" || o.Code != tc.want || o.HTTP != tc.status || o.Phase != phase || calls != wantCalls || strings.Contains(fmt.Sprint(o), "secret") {
				t.Fatal(o, calls)
			}
			if tc.want == "rate_limit" && o.UpstreamCode != "" {
				t.Fatal("unexpected upstream error code", o)
			}
		})
	}
}

func TestTaskTimeoutAndConfigurationFence(t *testing.T) {
	for _, fence := range []bool{false, true} {
		calls := 0
		c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond, Timeout: 10 * time.Millisecond,
			Transport: taskTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return reply(200, `{"errorId":0,"taskId":"id"}`)
				}
				return reply(200, `{"status":"processing"}`)
			})}
		_, o := c.Solve(t.Context(), testPlatform(t, PigeonW, "key"), Challenge{PageURL: "https://site.example/", SiteKey: "0x4-test"}, func(context.Context) error {
			if fence && calls > 0 {
				return fmt.Errorf("changed")
			}
			return nil
		})
		if fence && (o.Code != "config_changed" || calls != 1) || !fence && o.Code != "timeout" {
			t.Fatal(o, calls)
		}
	}
}

func TestProviderTaskErrors(t *testing.T) {
	for _, tc := range []struct {
		provider, code, want string
		status               int
		poll                 bool
	}{
		{PigeonW, "ERROR_WRONG_PAGEURL", "invalid_task", 200, false},
		{PigeonW, "ERROR_WRONG_CAPTCHA_ID", "task_not_found", 200, true},
		{PigeonW, "ERROR_PROXY_REQUIRED", "proxy_required", 200, true},
		{PigeonW, "ERROR_CF_CLEARANCE_FAILED", "clearance_failed", 200, true},
		{PigeonW, "ERROR_TIMEOUT", "platform_timeout", 200, true},
		{PigeonW, "ERROR_DAILY_LIMIT", "daily_limit", 429, false},
		{PigeonW, "ERROR_RATE_LIMIT", "rpm_limit", 429, true},
		{PigeonW, "ERROR_CONCURRENCY_LIMIT", "concurrency_limit", 429, false},
		{PigeonW, "ERROR_TOO_MUCH_REQUESTS", "rate_limit", 429, false},
		{PigeonW, "ERROR_TOO_MUCH_REQUESTS", "business_error", 200, false},
		{PigeonW, "ERROR_TASKID_INVALID", "business_error", 200, true},
		{SolverQ, "ERROR_TOO_MUCH_REQUESTS", "site_failure_limit", 200, false},
		{SolverQ, "ERROR_TOO_MUCH_REQUESTS", "site_failure_limit", 429, true},
		{SolverQ, "ERROR_TASKID_INVALID", "task_expired", 200, true},
		{SolverQ, "ERROR_TASKID_INVALID", "rate_limit", 429, true},
		{SolverQ, "ERROR_WRONG_CAPTCHA_ID", "task_expired", 200, true},
		{SolverQ, "ERROR_TASK_NOT_FOUND", "task_expired", 200, true},
		{SolverQ, "ERROR_TIMEOUT", "business_error", 200, true},
		{SolverQ, "ERROR_DAILY_LIMIT", "rate_limit", 429, false},
		{CloudflareSolver, "ERROR_KEY_DOES_NOT_EXIST", "key_invalid", 401, false},
		{CloudflareSolver, "ERROR_KEY_DOES_NOT_EXIST", "key_invalid", 401, true},
		{CloudflareSolver, "ERROR_WRONG_PAGEURL", "invalid_task", 200, false},
		{CloudflareSolver, "ERROR_WRONG_PAGEURL", "endpoint_not_found", 404, false},
		{CloudflareSolver, "ERROR_WRONG_CAPTCHA_ID", "task_expired", 200, true},
		{CloudflareSolver, "ERROR_CAPTCHA_UNSOLVABLE", "unsolvable", 200, true},
		{CloudflareSolver, "ERROR_NO_SLOT_AVAILABLE", "platform_busy", 200, true},
		{CloudflareSolver, "ERROR_PROXY_UNREACHABLE", "business_error", 200, true},
		{CloudflareSolver, "ERROR_TIMEOUT", "business_error", 200, true},
		{CloudflareSolver, "", "platform_unavailable", 502, true},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", tc.provider, tc.code, tc.status), func(t *testing.T) {
			calls := 0
			c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond, Transport: taskTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.poll && calls == 1 {
					return reply(200, `{"errorId":0,"taskId":"private-id"}`)
				}
				return reply(tc.status, fmt.Sprintf(`{"errorId":1,"errorCode":%q,"errorDescription":"private"}`, tc.code))
			})}
			token, got := c.Solve(t.Context(), testPlatform(t, tc.provider, "key", "http://solver.internal:3000"), Challenge{PageURL: "https://site.example/", SiteKey: "0x4-test"}, nil)
			want := Outcome{Code: tc.want, HTTP: tc.status, Phase: "create", UpstreamCode: tc.code}
			if tc.want == "business_error" || tc.want == "rate_limit" || tc.want == "endpoint_not_found" {
				want.UpstreamCode = ""
			}
			wantCalls := 1
			if tc.poll {
				want.Phase = "poll"
				wantCalls++
			}
			if token.Value != "" || got != want || calls != wantCalls {
				t.Fatalf("got %+v after %d calls, want %+v after %d calls", got, calls, want, wantCalls)
			}
		})
	}
}
