package service

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"signplex/internal/storetest"
	"signplex/internal/verification/verificationtest"
)

type balanceTransport func(*http.Request) (*http.Response, error)

func (f balanceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func platformResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func verificationConfig(t *testing.T) Config {
	t.Helper()
	db, err := storetest.Open(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	verificationtest.Install(t, db.DB)
	return Config{Store: db}
}

func TestPlatformBalanceContractsAndStorage(t *testing.T) {
	ctx := t.Context()
	c := verificationConfig(t)
	var logs bytes.Buffer
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	if _, err := c.SetUserAgent(ctx, "SignPlex-test"); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{verificationtest.PigeonW: "pigeon-test-key", verificationtest.SolverQ: "solver-test-key"}
	var solverRevision int64
	for id, key := range keys {
		saved, err := c.SaveVerificationPlatform(ctx, id, PlatformInput{Enabled: new(true), APIKey: &key})
		if err != nil {
			t.Fatal(err)
		}
		if id == verificationtest.SolverQ {
			solverRevision = saved.Revision
		}
		var box []byte
		if err := c.DB.QueryRow("SELECT api_key_box FROM verification_platforms WHERE provider=?", id).Scan(&box); err != nil || bytes.Contains(box, []byte(key)) {
			t.Fatal("missing encrypted key or key stored in plaintext", err)
		}
		other := verificationtest.PigeonW
		if id == verificationtest.PigeonW {
			other = verificationtest.SolverQ
		}
		if _, err := c.Vault.Token(verificationKeyScope, other, box); err == nil {
			t.Fatal("key can be used under a different provider")
		}
	}
	var reads int
	var now int64 = 100
	lastSuccess := make(map[string]int64)
	c.Now = func() time.Time { return time.Unix(now, 0) }
	for _, tc := range []struct {
		id                 string
		status             int
		body, result, want string
	}{
		{verificationtest.PigeonW, 200, `{"errorId":0,"balance":0,"quota_total":1000,"daily_used":0,"expires_at":"2030-01-01T00:00:00Z","private":"pigeon-test-key"}`, "ok", "0"},
		{verificationtest.SolverQ, 200, `{"errorId":0,"balance":27.25}`, "ok", "27.25"},
		{verificationtest.PigeonW, 200, `{"errorId":0}`, "invalid_response", "0"},
		{verificationtest.SolverQ, 200, `{"errorId":0,"balance":"0"}`, "invalid_response", "27.25"},
		{verificationtest.SolverQ, 200, `{"balance":0}`, "invalid_response", "27.25"},
		{verificationtest.PigeonW, 403, `{"errorCode":"ERROR_ACCOUNT_EXPIRED","errorDescription":"pigeon-test-key"}`, "account_expired", "0"},
		{verificationtest.PigeonW, 403, `{"errorCode":"ERROR_KEY_DENIED_ACCESS"}`, "account_disabled", "0"},
		{verificationtest.PigeonW, 503, `{"errorCode":"ERROR_NO_SLOT_AVAILABLE"}`, "platform_busy", "0"},
		{verificationtest.PigeonW, 503, `{"errorCode":"ERROR_SERVICE_UNAVAILABLE"}`, "platform_unavailable", "0"},
		{verificationtest.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_DAILY_LIMIT","errorDescription":"private","balance":99}`, "daily_limit", "0"},
		{verificationtest.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_RATE_LIMIT"}`, "rpm_limit", "0"},
		{verificationtest.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_CONCURRENCY_LIMIT"}`, "concurrency_limit", "0"},
		{verificationtest.PigeonW, 429, `{"errorCode":"private","errorDescription":"pigeon-test-key"}`, "rate_limit", "0"},
		{verificationtest.PigeonW, 429, `{"errorCode":"ERROR_RATE_LIMIT"`, "rate_limit", "0"},
		{verificationtest.PigeonW, 429, `{"errorCode":"ERROR_DAILY_LIMIT"}` + strings.Repeat(" ", 32<<10), "rate_limit", "0"},
		{verificationtest.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_TOO_MUCH_REQUESTS","errorDescription":"private","balance":99}`, "site_failure_limit", "27.25"},
		{verificationtest.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS","errorDescription":"solver-test-key"}`, "site_failure_limit", "27.25"},
		{verificationtest.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS"`, "rate_limit", "27.25"},
		{verificationtest.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS"}` + strings.Repeat(" ", 32<<10), "rate_limit", "27.25"},
		{verificationtest.SolverQ, 429, `{"errorCode":"private","errorDescription":"solver-test-key"}`, "rate_limit", "27.25"},
		{verificationtest.SolverQ, 429, `{"errorCode":"ERROR_DAILY_LIMIT"}`, "rate_limit", "27.25"},
		{verificationtest.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_SERVICE_UNAVALIABLE"}`, "platform_unavailable", "27.25"},
		{verificationtest.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_ZERO_BALANCE","balance":0}`, "insufficient_balance", "27.25"},
		{verificationtest.PigeonW, 401, `{"errorId":0,"balance":99}`, "key_invalid", "0"},
		{verificationtest.SolverQ, 429, "solver-test-key", "rate_limit", "27.25"},
		{verificationtest.PigeonW, 307, "", "redirect", "0"},
		{verificationtest.SolverQ, 0, "", "network", "27.25"},
		{verificationtest.PigeonW, 200, `{"errorId":0,"balance":9007199254740993}`, "ok", "9007199254740993"},
	} {
		now++
		before := reads
		p, err := c.RefreshVerificationBalance(ctx, tc.id, balanceTransport(func(r *http.Request) (*http.Response, error) {
			reads++
			if r.UserAgent() != "SignPlex-test" || len(r.Cookies()) != 0 {
				t.Error("incorrect shared headers")
			}
			if tc.id == verificationtest.PigeonW {
				if r.URL.String() != "https://cloudflare.pigeonw.com/balance" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+keys[tc.id] || (r.Body != nil && r.Body != http.NoBody) {
					t.Error("incorrect PigeonW balance request")
				}
			} else {
				var body map[string]string
				if r.URL.String() != "https://solver.000.moe/getBalance" || r.Method != "POST" || r.Header.Get("Authorization") != "" ||
					r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["clientKey"] != keys[tc.id] {
					t.Error("incorrect SolverQ balance request")
				}
			}
			if tc.status == 0 {
				return nil, errors.New("private upstream information")
			}
			resp := platformResponse(tc.status, tc.body)
			if tc.status == 307 {
				resp.Header.Set("Location", "https://elsewhere.invalid/")
			}
			return resp, nil
		}))
		var entry map[string]any
		if strings.Contains(logs.String(), "test-key") || strings.Contains(logs.String(), "private") ||
			json.Unmarshal(logs.Bytes(), &entry) != nil || entry["phase"] != "balance" || entry["result"] != tc.result {
			t.Fatal("missing or unsanitized balance log", tc.id, tc.result)
		}
		if tc.status == 429 || tc.result == "site_failure_limit" {
			want := map[string]any{
				"daily_limit":        "ERROR_DAILY_LIMIT",
				"rpm_limit":          "ERROR_RATE_LIMIT",
				"concurrency_limit":  "ERROR_CONCURRENCY_LIMIT",
				"site_failure_limit": "ERROR_TOO_MUCH_REQUESTS",
			}
			if entry["upstream_code"] != want[tc.result] {
				t.Fatal("incorrect or unsafe limit code in log", tc.id, tc.result)
			}
		}
		logs.Reset()
		if err != nil || reads-before != 1 || p.LastResult != tc.result || p.BalanceResult != "" || p.LastHTTP != tc.status || p.Balance == nil ||
			*p.Balance != tc.want || p.TestedAt == nil || *p.TestedAt != now || p.ObservedAt == nil {
			t.Fatalf("%s: unexpected balance result %+v, err %v", tc.id, p, err)
		}
		if tc.result == "ok" {
			lastSuccess[tc.id] = now
			var stored, storageType string
			if err := c.DB.QueryRowContext(ctx, "SELECT balance,typeof(balance) FROM verification_platforms WHERE provider=?", tc.id).Scan(&stored, &storageType); err != nil {
				t.Fatal(err)
			}
			if stored != tc.want || storageType != "text" {
				t.Fatalf("unexpected stored balance %q (%s)", stored, storageType)
			}
		}
		data, _ := json.Marshal(p)
		if *p.ObservedAt != lastSuccess[tc.id] || bytes.Contains(data, []byte("test-key")) || bytes.Contains(data, []byte("private")) {
			t.Fatal("balance timestamp changed or upstream private data escaped")
		}
	}
	p, err := c.SaveVerificationPlatform(ctx, verificationtest.PigeonW, PlatformInput{Enabled: new(false)})
	if err != nil || p.Enabled || !p.HasAPIKey || p.Balance == nil {
		t.Fatal("disabling lost the key or balance", err)
	}
	if _, err = c.RefreshVerificationBalance(ctx, verificationtest.PigeonW, balanceTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("disabled provider was contacted")
		return nil, nil
	})); !errors.Is(err, ErrPlatformDisabled) {
		t.Fatal(err)
	}
	if p, err = c.SaveVerificationPlatform(ctx, verificationtest.PigeonW, PlatformInput{Enabled: new(true)}); err != nil || !p.Enabled || p.Balance == nil {
		t.Fatal("could not reuse saved key", err)
	}
	rev := p.Revision
	if p, err = c.SaveVerificationPlatform(ctx, verificationtest.PigeonW, PlatformInput{APIKey: new(keys[verificationtest.PigeonW])}); err != nil || p.Revision != rev || p.Balance == nil {
		t.Fatal("saving the same key invalidated its reading", err)
	}
	if p, err = c.SaveVerificationPlatform(ctx, verificationtest.PigeonW, PlatformInput{APIKey: new("replacement")}); err != nil || !p.Enabled || !p.HasAPIKey ||
		p.Revision == rev || p.Balance != nil || p.ObservedAt != nil || p.LastResult != "" {
		t.Fatal("replacement retained a previous key's readings", err)
	}
	if _, err := c.ClearVerificationKey(ctx, verificationtest.PigeonW, rev); !errors.Is(err, ErrPlatformChanged) {
		t.Fatal("stale clear accepted", err)
	}
	cred, revision, err := c.VerificationCredential(ctx, verificationtest.PigeonW)
	if err != nil || revision != p.Revision || cred.Key != "replacement" {
		t.Fatal("stale clear modified the replacement key", err)
	}
	if p, err = c.ClearVerificationKey(ctx, verificationtest.SolverQ, solverRevision); err != nil || p.Enabled || p.HasAPIKey || p.Balance != nil || p.TestedAt != nil {
		t.Fatal("clear retained credential or query data", err)
	}
}

func TestPlatformProbeCannotOverwriteLaterChange(t *testing.T) {
	for _, change := range []string{"disable", "replace", "clear", "newer_probe"} {
		t.Run(change, func(t *testing.T) {
			ctx, c := t.Context(), verificationConfig(t)
			const id = verificationtest.SolverQ
			saved, err := c.SaveVerificationPlatform(ctx, id, PlatformInput{Enabled: new(true), APIKey: new("old-key")})
			if err != nil {
				t.Fatal(err)
			}
			// Interleave another administrator's operation between the HTTP send and the writeback.
			_, err = c.RefreshVerificationBalance(ctx, id, balanceTransport(func(*http.Request) (*http.Response, error) {
				var err error
				switch change {
				case "disable":
					_, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{Enabled: new(false)})
				case "replace":
					_, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{APIKey: new("new-key")})
				case "clear":
					_, err = c.ClearVerificationKey(ctx, id, saved.Revision)
				case "newer_probe":
					_, err = c.RefreshVerificationBalance(ctx, id, balanceTransport(func(*http.Request) (*http.Response, error) {
						return platformResponse(200, `{"errorId":0,"balance":12}`), nil
					}))
				}
				if err != nil {
					t.Fatal(err)
				}
				return platformResponse(200, `{"errorId":0,"balance":1}`), nil
			}))
			if !errors.Is(err, ErrPlatformChanged) {
				t.Fatal("accepted obsolete response", err)
			}
			platforms, err := c.VerificationPlatforms(ctx)
			if err != nil || len(platforms) != 3 || platforms[0].TestedAt != nil || platforms[1].TestedAt != nil {
				t.Fatal(err)
			}
			p := platforms[2]
			if change == "newer_probe" {
				if p.Balance == nil || *p.Balance != "12" {
					t.Fatal("newer reading was overwritten")
				}
			} else if p.TestedAt != nil || p.Balance != nil || p.Enabled != (change == "replace") || p.HasAPIKey != (change != "clear") {
				t.Fatal("obsolete result survived a configuration change", p)
			}
		})
	}
}

func TestCloudflareSolverSettingsAndConnectionTest(t *testing.T) {
	ctx := t.Context()
	c := verificationConfig(t)
	var logs bytes.Buffer
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	var now int64 = 100
	c.Now = func() time.Time { return time.Unix(now, 0) }
	const id = verificationtest.CloudflareSolver
	platforms, err := c.VerificationPlatforms(ctx)
	if err != nil || len(platforms) != 3 || platforms[0].Provider != id || platforms[0].Enabled || platforms[0].HasAPIKey || platforms[0].BaseURL != "" {
		t.Fatal("new platform is not listed first and disabled", platforms, err)
	}
	var invalid InvalidInput
	for _, tc := range []struct {
		provider   string
		enabled    *bool
		url, key   *string
		wantDetail string
	}{
		{id, nil, nil, nil, "请提供"},
		{id, new(true), nil, nil, "API 地址"},
		{id, new(true), new("http://solver.internal:3000"), nil, "API Key"},
		{id, new(true), new(""), new("solver-test-key"), "API 地址"},
		{id, nil, new("ftp://solver.internal"), nil, "API 地址"},
		{id, nil, new("http://user:secret@solver.internal"), nil, "API 地址"},
		{id, nil, new("http://solver.internal/?key=secret"), nil, "API 地址"},
		{id, nil, new("http://solver.internal/#secret"), nil, "API 地址"},
		{verificationtest.PigeonW, nil, new("https://cloudflare.pigeonw.com?private"), nil, "API 地址"},
	} {
		input := PlatformInput{Enabled: tc.enabled, BaseURL: tc.url, APIKey: tc.key}
		if _, err := c.SaveVerificationPlatform(ctx, tc.provider, input); !errors.As(err, &invalid) || !strings.Contains(err.Error(), tc.wantDetail) {
			t.Fatalf("accepted invalid settings %+v: %v", tc, err)
		}
	}
	p, err := c.SaveVerificationPlatform(ctx, id, PlatformInput{BaseURL: new(" http://solver.internal:3000/prefix/ ")})
	if err != nil || p.Enabled || p.BaseURL != "http://solver.internal:3000/prefix" || p.Revision != 2 {
		t.Fatal("address was not saved in normalized form", p, err)
	}
	if p, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{Enabled: new(true), APIKey: new("solver-test-key")}); err != nil || !p.Enabled || !p.HasAPIKey || p.Revision != 3 {
		t.Fatal("could not enable a complete configuration", p, err)
	}
	var box []byte
	if err := c.DB.QueryRow("SELECT api_key_box FROM verification_platforms WHERE provider=?", id).Scan(&box); err != nil || bytes.Contains(box, []byte("solver-test-key")) {
		t.Fatal("key stored in plaintext", err)
	}
	if cred, _, err := c.VerificationCredential(ctx, id); err != nil || cred.Name != p.Name || cred.BaseURL != "http://solver.internal:3000/prefix" || cred.Key != "solver-test-key" || cred.Config == nil || cred.Config.Test.Verify == nil {
		t.Fatal("worker cannot read the saved configuration", err)
	}
	var paths []string
	test := func(respond func(*http.Request) *http.Response) (VerificationPlatform, error) {
		now++
		paths = paths[:0]
		logs.Reset()
		return c.TestVerificationPlatform(ctx, id, balanceTransport(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			if r.URL.Host != "solver.internal:3000" || r.Method != "GET" || strings.Contains(r.URL.RawQuery, "solver-test-key") {
				t.Error("incorrect connection test request", r.URL)
			}
			if r.URL.Path == "/prefix/health" {
				if r.Header.Get("Authorization") != "" {
					t.Error("key sent to the public health endpoint")
				}
				return platformResponse(200, `{"status":"ok","capacity":8,"available":8,"active":0}`), nil
			}
			if r.Header.Get("Authorization") != "Bearer solver-test-key" {
				t.Error("key probe without the saved key")
			}
			return respond(r), nil
		}))
	}
	p, err = test(func(*http.Request) *http.Response {
		return platformResponse(200, `{"errorId":1,"errorCode":"ERROR_WRONG_CAPTCHA_ID","errorDescription":"private"}`)
	})
	var entry map[string]any
	if err != nil || p.LastResult != "ok" || p.LastHTTP != 200 || p.TestedAt == nil || *p.TestedAt != now || p.Balance != nil || p.ObservedAt != nil ||
		!slices.Equal(paths, []string{"/prefix/health", "/prefix/result"}) {
		t.Fatal("unexpected connection test result", p, paths, err)
	}
	if strings.Contains(logs.String(), "solver-test-key") || strings.Contains(logs.String(), "private") ||
		json.Unmarshal(logs.Bytes(), &entry) != nil || entry["phase"] != "auth" || entry["result"] != "ok" || entry["msg"] != "verification platform connection tested" {
		t.Fatal("missing or unsanitized connection log", logs.String())
	}
	data, _ := json.Marshal(p)
	if bytes.Contains(data, []byte("solver-test-key")) || !bytes.Contains(data, []byte(`"base_url":"http://solver.internal:3000/prefix"`)) {
		t.Fatal("unexpected public platform data", string(data))
	}
	if p, err = test(func(*http.Request) *http.Response {
		return platformResponse(401, `{"errorId":1,"errorCode":"ERROR_KEY_DOES_NOT_EXIST","errorDescription":"Unauthorized"}`)
	}); err != nil || p.LastResult != "key_invalid" || p.LastHTTP != 401 {
		t.Fatal("rejected key was not reported", p, err)
	}
	rev := p.Revision
	if p, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{BaseURL: new("http://solver.internal:3000/prefix///"), APIKey: new("solver-test-key")}); err != nil || p.Revision != rev || p.LastResult != "key_invalid" {
		t.Fatal("saving the same settings invalidated the test result", p, err)
	}
	// A different address fences the in-flight test and every older task.
	if _, err = test(func(*http.Request) *http.Response {
		if _, err := c.SaveVerificationPlatform(ctx, id, PlatformInput{BaseURL: new("https://solver.example"), APIKey: new("replacement-key")}); err != nil {
			t.Fatal(err)
		}
		return platformResponse(200, `{"errorId":1,"errorCode":"ERROR_WRONG_CAPTCHA_ID"}`)
	}); !errors.Is(err, ErrPlatformChanged) {
		t.Fatal("accepted a test of the previous address", err)
	}
	if platforms, err = c.VerificationPlatforms(ctx); err != nil || platforms[0].Revision != rev+1 || platforms[0].TestedAt != nil || platforms[0].LastResult != "" || platforms[0].BaseURL != "https://solver.example" {
		t.Fatal("address change kept the previous test result", platforms[0], err)
	}
	if _, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{BaseURL: new("")}); !errors.As(err, &invalid) {
		t.Fatal("removed the address of an enabled platform", err)
	}
	for _, provider := range []string{"unknown"} {
		if _, err = c.TestVerificationPlatform(ctx, provider, nil); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("connection test is limited to Cloudflare Solver", provider, err)
		}
	}
	if _, err = c.RefreshVerificationBalance(ctx, id, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("Cloudflare Solver has no balance endpoint", err)
	}
	if p, err = c.ClearVerificationKey(ctx, id, platforms[0].Revision); err != nil || p.Enabled || p.HasAPIKey || p.BaseURL != "https://solver.example" || p.TestedAt != nil {
		t.Fatal("clearing the key should disable the platform and keep its address", p, err)
	}
	if _, err = c.TestVerificationPlatform(ctx, id, balanceTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("disabled platform was contacted")
		return nil, nil
	})); !errors.Is(err, ErrPlatformDisabled) {
		t.Fatal(err)
	}
	if p, err = c.SaveVerificationPlatform(ctx, id, PlatformInput{BaseURL: new("")}); err != nil || p.BaseURL != "" {
		t.Fatal("could not remove the address of a disabled platform", p, err)
	}
}
