package customhttp

import (
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"testing"

	"signplex/internal/checkinrule"
)

func exampleConfig() Config {
	return Config{
		CredentialFields: []CredentialField{{Name: "cookie", Required: true}, {Name: "token", Required: true}},
		Headers:          map[string]string{"Cookie": "{{credentials.cookie}}", "Authorization": "Bearer {{credentials.token}}"},
		Submit:           SubmitConfig{Request: Request{Path: "/sign"}, Success: checkinrule.Rule{Field: "ok", Value: json.RawMessage("true")}},
	}
}

func TestTemplatesEncodeEachValueWithoutChangingStructure(t *testing.T) {
	c := exampleConfig()
	c.Submit.Request = Request{Method: "POST", Path: "/sign", BodyType: "json",
		Query:   map[string]string{"key": "{{credentials.token}}", "day": "{{date}}"},
		Headers: map[string]string{"authorization": "Key {{credentials.token}}"},
		JSON:    json.RawMessage(`{"token":"{{credentials.token}}","nested":["{{date}}",9007199254740993,true],"number":4}`)}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	secret := `a&admin=1+"/中文\\{{date}}`
	values := map[string]string{"cookie": "sid=private", "token": secret}
	r, err := c.Prepare(t.Context(), "https://example.com/app", "2026-11-27", values, c.Submit.Request)
	if err != nil {
		t.Fatal(err)
	}
	if r.URL.Path != "/app/sign" || len(r.URL.Query()) != 2 || r.URL.Query().Get("key") != secret || r.Header.Get("Authorization") != "Key "+secret || r.Header.Get("Cookie") != "sid=private" {
		t.Fatal("template changed request structure or headers")
	}
	raw, _ := io.ReadAll(r.Body)
	body, err := checkinrule.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := checkinrule.Field(body, "token")
	number, _ := checkinrule.Field(body, "nested.1")
	if got != secret || number != json.Number("9007199254740993") {
		t.Fatal("JSON escaping or number precision lost")
	}
	c.Submit.Request.BodyType, c.Submit.Request.JSON = "form", nil
	c.Submit.Request.Form = map[string]string{"key": "{{credentials.token}}", "day": "{{date}}"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	r, err = c.Prepare(t.Context(), "https://example.com/app", "2026-11-27", values, c.Submit.Request)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(r.Body)
	form, err := url.ParseQuery(string(raw))
	if err != nil || len(form) != 2 || form.Get("key") != secret || form.Get("day") != "2026-11-27" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Fatal("unsafe form encoding", err)
	}
	values["cookie"] = "private\r\nX-Injection: true"
	if _, err := c.Prepare(t.Context(), "https://example.com", "2026-11-27", values, c.Submit.Request); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("header injection accepted or credential leaked")
	}
}

func TestInvalidConfigurationsRejectedBeforeNetwork(t *testing.T) {
	cases := map[string]func(*Config){
		"external path":     func(c *Config) { c.Submit.Request.Path = "//external.example/sign" },
		"path variable":     func(c *Config) { c.Submit.Request.Path = "/{{credentials.token}}" },
		"encoded traversal": func(c *Config) { c.Submit.Request.Path = "/%2e%2e/sign" },
		"path query":        func(c *Config) { c.Submit.Request.Path = "/sign?key=secret" },
		"missing rule":      func(c *Config) { c.Submit.Success = checkinrule.Rule{} },
		"duplicate rule":    func(c *Config) { c.Submit.Duplicate = &c.Submit.Success },
		"unknown field":     func(c *Config) { c.Headers["X-Key"] = "{{credentials.missing}}" },
		"unknown variable":  func(c *Config) { c.Headers["X-Key"] = "{{account.name}}" },
		"header casing":     func(c *Config) { c.Headers["cookie"] = "{{credentials.cookie}}" },
		"static secret":     func(c *Config) { c.Headers["Cookie"] = "sid=secret" },
		"ua override":       func(c *Config) { c.Headers["User-Agent"] = "UA" },
		"idempotency":       func(c *Config) { c.Headers["Idempotency-Key"] = "abc" },
		"get body":          func(c *Config) { c.Submit.Request.Method, c.Submit.Request.BodyType = "GET", "form" },
		"json key": func(c *Config) {
			c.Submit.Request.BodyType = "json"
			c.Submit.Request.JSON = json.RawMessage(`{"{{credentials.token}}":1}`)
		},
		"json array":    func(c *Config) { c.Submit.Request.BodyType = "json"; c.Submit.Request.JSON = json.RawMessage(`[]`) },
		"status method": func(c *Config) { c.Status = &StatusConfig{Request: Request{Method: "POST", Path: "/state"}} },
		"quota rate":    func(c *Config) { c.Reward = AmountFormat{Unit: "quota", QuotaPerUSD: "0"} },
		"turnstile collision": func(c *Config) {
			c.Turnstile = &TurnstileConfig{SiteKey: "key", TokenField: "token", TokenLocation: "query"}
			c.Submit.Request.Query = map[string]string{"token": "value"}
		},
		"turnstile wrong body": func(c *Config) { c.Turnstile = &TurnstileConfig{SiteKey: "key", TokenLocation: "json"} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			c := exampleConfig()
			change(&c)
			if err := c.Validate(); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestAmountsAndSensitiveRewards(t *testing.T) {
	for _, tc := range []struct{ unit, rate, value, want string }{
		{"usd", "", "1.2300", "1.23"}, {"quota", "500000", "750000", "1.5"},
		{"quota", "3", "1", "0.333333333333"}, {"usd", "", "-2.5", "-2.5"},
		{"usd", "", "1/2", ""}, {"quota", "0", "12", ""}, {"usd", "", "NaN", ""},
	} {
		v := (AmountFormat{Unit: tc.unit, QuotaPerUSD: tc.rate}).USD(tc.value)
		if tc.want == "" {
			if v != nil {
				t.Fatal(tc, *v)
			}
			continue
		}
		if v == nil || *v != tc.want {
			t.Fatal(tc, v)
		}
	}
	values := map[string]string{"key": "private-token"}
	if SafeValue(new("private-token"), values) != nil || SafeValue(new("echo:private-token"), values) != nil || SafeValue(new("7 积分"), values) == nil {
		t.Fatal("incorrect sensitive reward filtering")
	}
}
