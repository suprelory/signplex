package verification

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"signplex/internal/checkinrule"
)

func TestIndependentTaskRules(t *testing.T) {
	p := Platform{Key: "demo-key", BaseURL: "https://service.invalid/test", Config: &Config{
		Create: Endpoint{Method: "POST", Path: "/start", Auth: "header", KeyField: "X-Client",
			JSON:    json.RawMessage(`{"args":{"url":"{{page_url}}","context":{"name":"{{action}}"}}}`),
			Success: &checkinrule.Rule{Field: "ok", Value: json.RawMessage("true")}},
		Poll:     Endpoint{Method: "GET", Path: "/state", Auth: "none", Query: map[string]string{"number": "{{task_id}}"}},
		Interval: 1, TaskIDField: "job.id", StatusField: "job.state", Pending: "busy", Ready: "done", ResultField: "data.0.value", Test: TestConfig{Mode: "none"},
	}}
	if err := p.Config.Validate(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := TaskClient{PollInterval: time.Millisecond, UserAgent: taskUA, Transport: taskTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			if r.URL.Path != "/test/start" || r.Header.Get("X-Client") != "demo-key" || r.Header.Get("Authorization") != "" {
				t.Fatal("custom header")
			}
			var body map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["args"]["url"] != "https://site.invalid/" || len(body["args"]) != 1 {
				t.Fatal("optional fields not omitted")
			}
			return reply(200, `{"ok":true,"job":{"id":1234567890123456789}}`)
		case 2:
			if r.URL.Path != "/test/state" || r.URL.Query().Get("number") != "1234567890123456789" || r.Header.Get("X-Client") != "" {
				t.Fatal("ID or auth leaked")
			}
			return reply(200, `{"job":{"state":"busy"}}`)
		}
		return reply(200, `{"job":{"state":"done"},"data":[{"value":"mock-result"}]}`)
	})}
	token, out := client.Solve(t.Context(), p, Challenge{PageURL: "https://site.invalid/", SiteKey: "public"}, nil)
	if calls != 3 || out.Code != "ok" || token.Value != "mock-result" {
		t.Fatal(calls, out)
	}
}

func TestPollIntervalBounds(t *testing.T) {
	cfg := testPlatform(t, PigeonW, "key").Config
	for _, seconds := range []int{0, 1, 60, 61, 90} {
		cfg.Interval = seconds
		err := cfg.Validate()
		if (err == nil) != (seconds >= 1 && seconds <= 60) {
			t.Errorf("interval %d: %v", seconds, err)
		}
	}
}

func TestRejectInvalidRules(t *testing.T) {
	for _, change := range []func(c *Config){
		func(c *Config) { c.Poll.Path = "//foreign.invalid/job" },
		func(c *Config) { c.Poll.Path = "/%2e%2e/out" },
		func(c *Config) { c.Create.Query["api_key"] = "private" },
		func(c *Config) { c.Poll.Query["id"] = "{{page_url}}" },
		func(c *Config) { c.Poll.Query = nil },
		func(c *Config) { c.Create.Headers = map[string]string{"Authorization": "private"} },
		func(c *Config) { c.Create.Auth = "header"; c.Create.KeyField = "Host" },
		func(c *Config) {
			c.Create.Method = "POST"
			c.Create.JSON = json.RawMessage(`{"auth":{"clientKey":"private"}}`)
		},
		func(c *Config) { c.Pending = c.Ready },
		func(c *Config) { c.Test.Request.Path = c.Create.Path },
		func(c *Config) { c.Test = TestConfig{Mode: "balance"} },
		func(c *Config) {
			c.Balance = &BalanceConfig{Request: Endpoint{Method: "GET", Path: "/balance", Auth: "none"}, Field: "data..left"}
		},
		func(c *Config) { c.Errors = map[string]string{"E1": "ok"} },
	} {
		cfg := testPlatform(t, CloudflareSolver, "key").Config
		change(cfg)
		if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid rules accepted or leaked %v", err)
		}
	}
}
