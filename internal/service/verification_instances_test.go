package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"signplex/internal/storetest"
	"signplex/internal/verification"
)

func instanceConfig(t *testing.T) (Config, PlatformInput) {
	t.Helper()
	s, err := storetest.Open(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	rules := verification.Config{
		Create:      verification.Endpoint{Method: "POST", Path: "/jobs", Auth: "header", KeyField: "X-Private"},
		Poll:        verification.Endpoint{Method: "GET", Path: "/jobs/lookup", Auth: "bearer", Query: map[string]string{"ref": "{{task_id}}"}},
		TaskIDField: "job.ref", StatusField: "job.state", Pending: "waiting", Ready: "done", ResultField: "job.output", Interval: 2,
		Test:    verification.TestConfig{Mode: "custom", Request: &verification.Endpoint{Method: "GET", Path: "/status", Auth: "none"}},
		Balance: &verification.BalanceConfig{Request: verification.Endpoint{Method: "POST", Path: "/quota", Auth: "json", KeyField: "credential"}, Field: "data.left"},
	}
	return Config{Store: s}, PlatformInput{Name: new("实例"), APIKey: new("instance-secret"), BaseURL: new("https://example.invalid/root/"), Enabled: new(true), Config: &rules}
}

func TestMultipleInstancesAndOrder(t *testing.T) {
	ctx := t.Context()
	c, in := instanceConfig(t)
	items, err := c.VerificationPlatforms(ctx)
	if err != nil || items == nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	for i := range 8 {
		id, err := c.SaveVerificationPlatform(ctx, "", in)
		if err != nil || id.Provider == "" || id.Name != "实例" {
			t.Fatal(err)
		}
		p, _, err := c.VerificationCredential(ctx, id.Provider)
		if err != nil || p.Key != "instance-secret" || p.BaseURL != "https://example.invalid/root" {
			t.Fatal(err)
		}
		if i == 2 {
			if err := c.DeleteVerificationPlatform(ctx, id.Provider, id.Revision); err != nil {
				t.Fatal(err)
			}
		}
	}
	items, err = c.VerificationPlatforms(ctx)
	if err != nil || len(items) != 7 {
		t.Fatal(len(items), err)
	}
	a, b := items[0], items[6]
	if err := c.MoveVerificationPlatform(ctx, b.Provider, a.Provider); err != nil {
		t.Fatal(err)
	}
	items, err = c.VerificationPlatforms(ctx)
	if err != nil || items[0].Provider != b.Provider || items[1].Provider != a.Provider {
		t.Fatal("move up", err)
	}
	if err := c.MoveVerificationPlatform(ctx, b.Provider, items[6].Provider); err != nil {
		t.Fatal(err)
	}
	items, err = c.VerificationPlatforms(ctx)
	if err != nil || items[6].Provider != b.Provider || items[0].Provider != a.Provider {
		t.Fatal("move down", err)
	}
	if _, err = c.SaveVerificationPlatform(ctx, a.Provider, PlatformInput{BaseURL: new("https://other.invalid")}); err == nil {
		t.Fatal("old credential forwarded to different destination")
	}
	if _, err = c.SaveVerificationPlatform(ctx, a.Provider, PlatformInput{Name: new("新版"), Revision: &a.Revision}); err != nil {
		t.Fatal(err)
	}
	if err = c.DeleteVerificationPlatform(ctx, a.Provider, a.Revision); !errors.Is(err, ErrPlatformChanged) {
		t.Fatal("stale deletion", err)
	}
	if _, err = c.SaveVerificationPlatform(ctx, a.Provider, PlatformInput{Enabled: new(false), Revision: &a.Revision}); !errors.Is(err, ErrPlatformChanged) {
		t.Fatal("stale edit", err)
	}
	in.Config.Create.Auth = "none"
	in.Config.Create.KeyField = ""
	in.Config.Poll.Auth = "none"
	in.Config.Balance = nil
	in.APIKey = nil
	p, err := c.SaveVerificationPlatform(ctx, "", in)
	if err != nil || !p.Enabled || p.HasAPIKey {
		t.Fatal("keyless", err)
	}
	if _, _, err = c.VerificationCredential(ctx, p.Provider); err != nil {
		t.Fatal(err)
	}
}

func TestVerificationMetadataUpdates(t *testing.T) {
	ctx := t.Context()
	c, in := instanceConfig(t)
	p, err := c.SaveVerificationPlatform(ctx, "", in)
	if err != nil {
		t.Fatal(err)
	}
	// UPDATE OF also catches rewrites that would store identical values.
	if _, err := c.DB.ExecContext(ctx, `CREATE TEMP TRIGGER check_metadata_only
		BEFORE UPDATE OF config,api_key_box,base_url,balance,observed_at,tested_at,last_result,last_http,balance_result
		ON verification_platforms BEGIN SELECT RAISE(ABORT, 'unexpected platform rewrite'); END`); err != nil {
		t.Fatal(err)
	}
	for _, input := range []PlatformInput{{Name: new("改名")}, {Enabled: new(false)}, {Enabled: new(true)}} {
		input.Revision = &p.Revision
		next, err := c.SaveVerificationPlatform(ctx, p.Provider, input)
		if err != nil || next.Revision != p.Revision+1 || next.Name != "改名" || !next.HasAPIKey || next.Config.Interval != in.Config.Interval {
			t.Fatal("unexpected platform after metadata update", next, err)
		}
		if input.Enabled != nil && next.Enabled != *input.Enabled {
			t.Fatal("activation state not updated")
		}
		p = next
	}
	same, err := c.SaveVerificationPlatform(ctx, p.Provider, PlatformInput{Name: &p.Name, Enabled: &p.Enabled})
	if err != nil || same.Revision != p.Revision {
		t.Fatal("no-op changed revision", err)
	}
	if _, err := c.SaveVerificationPlatform(ctx, p.Provider, PlatformInput{Name: new(" "), Enabled: new(false)}); err == nil {
		t.Fatal("empty name accepted")
	}
	stored, err := c.VerificationPlatforms(ctx)
	if err != nil || len(stored) != 1 || stored[0].Name != p.Name || !stored[0].Enabled || stored[0].Revision != p.Revision {
		t.Fatal("stored metadata differs from returned platform", stored, err)
	}
}

func TestVerificationNumericErrorCodes(t *testing.T) {
	ctx := t.Context()
	c, in := instanceConfig(t)
	in.Config.ErrorField = "code"
	in.Config.Errors = map[string]string{"321": "key_invalid", "429:321": "daily_limit", "9007199254740993": "account_expired"}
	p, err := c.SaveVerificationPlatform(ctx, "", in)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status int
		code   string
		want   string
	}{
		{200, "0", "ok"}, {200, `"0"`, "ok"},
		{200, "321", "key_invalid"}, {200, `"321"`, "key_invalid"},
		{200, "3.21e2", "key_invalid"}, {200, "9007199254740993", "account_expired"},
		{200, "123", "business_error"}, {429, "321", "daily_limit"},
	} {
		transport := balanceTransport(func(*http.Request) (*http.Response, error) {
			left := "0"
			if tc.want == "ok" {
				left = "25"
			}
			return platformResponse(tc.status, `{"code":`+tc.code+`,"data":{"left":`+left+`}}`), nil
		})
		check, err := c.TestVerificationPlatform(ctx, p.Provider, transport)
		if err != nil || check.LastResult != tc.want {
			t.Fatalf("test code %s: %s, %v", tc.code, check.LastResult, err)
		}
		quota, err := c.RefreshVerificationBalance(ctx, p.Provider, transport)
		if err != nil || quota.BalanceResult != tc.want || quota.Balance == nil || *quota.Balance != "25" {
			t.Fatalf("balance code %s: %s, %v", tc.code, quota.BalanceResult, err)
		}
	}
}

func TestIndependentVerificationProbes(t *testing.T) {
	ctx := t.Context()
	c, in := instanceConfig(t)
	p, err := c.SaveVerificationPlatform(ctx, "", in)
	if err != nil {
		t.Fatal(err)
	}
	transport := balanceTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/root/quota" || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			t.Fatal("wrong endpoint")
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["credential"] != "instance-secret" {
			t.Fatal("missing JSON auth", err)
		}
		_, err := c.TestVerificationPlatform(ctx, p.Provider, balanceTransport(func(probe *http.Request) (*http.Response, error) {
			if probe.URL.Path != "/root/status" || probe.Header.Get("Authorization") != "" {
				t.Fatal("wrong public probe")
			}
			return platformResponse(503, `{}`), nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		return platformResponse(200, `{"data":{"left":0}}`), nil
	})
	got, err := c.RefreshVerificationBalance(ctx, p.Provider, transport)
	if err != nil || got.LastHTTP != 503 || got.LastResult != "platform_unavailable" || got.BalanceResult != "ok" || got.Balance == nil || *got.Balance != "0" || got.ObservedAt == nil {
		t.Fatal(got, err)
	}
	raw, err := json.Marshal(got)
	var view map[string]any
	if err != nil || json.Unmarshal(raw, &view) != nil || view["balance"] != "0" || bytes.Contains(raw, []byte("instance-secret")) {
		t.Fatal("invalid public balance or secret in public settings", err)
	}
	in.Config.Create.Headers = map[string]string{}
	same, err := c.SaveVerificationPlatform(ctx, p.Provider, in)
	if err != nil || same.Revision != p.Revision || same.Balance == nil {
		t.Fatal("lost balance", err)
	}
	renamed, err := c.SaveVerificationPlatform(ctx, p.Provider, PlatformInput{Name: new("新名称")})
	if err != nil || renamed.Revision != p.Revision+1 || !renamed.HasAPIKey || renamed.Balance == nil || *renamed.Balance != "0" || renamed.LastHTTP != 503 {
		t.Fatal("rename changed the key or probe results", err)
	}
	_, err = c.TestVerificationPlatform(ctx, p.Provider, balanceTransport(func(r *http.Request) (*http.Response, error) {
		if err := c.DeleteVerificationPlatform(ctx, p.Provider, renamed.Revision); err != nil {
			t.Fatal(err)
		}
		return platformResponse(200, `{}`), nil
	}))
	if !errors.Is(err, ErrPlatformChanged) {
		t.Fatal("deleted instance accepted writeback", err)
	}
}
