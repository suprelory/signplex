package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"signplex/internal/storetest"
	"signplex/internal/verification"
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
	return Config{Store: db}
}

func TestPlatformBalanceContractsAndSnapshots(t *testing.T) {
	ctx := t.Context()
	c := verificationConfig(t)
	var logs bytes.Buffer
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	if _, err := c.SetUserAgent(ctx, "SignPlex-test"); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{verification.PigeonW: "pigeon-test-key", verification.SolverQ: "solver-test-key"}
	for id, key := range keys {
		if _, err := c.UpdateVerificationPlatform(ctx, id, new(true), &key); err != nil {
			t.Fatal(err)
		}
		var box []byte
		if err := c.DB.QueryRow("SELECT api_key_box FROM verification_platforms WHERE provider=?", id).Scan(&box); err != nil || bytes.Contains(box, []byte(key)) {
			t.Fatal("missing encrypted key or key stored in plaintext", err)
		}
		other := verification.PigeonW
		if id == verification.PigeonW {
			other = verification.SolverQ
		}
		if _, err := c.Vault.Token(verificationKeyScope, other, box); err == nil {
			t.Fatal("key can be used under a different provider")
		}
	}
	var reads int
	var now int64 = 100
	c.Now = func() time.Time { return time.Unix(now, 0) }
	for _, tc := range []struct {
		id                 string
		status             int
		body, result, want string
	}{
		{verification.PigeonW, 200, `{"errorId":0,"balance":0,"quota_total":9007199254740993,"daily_used":0,"expires_at":null,"private":"pigeon-test-key"}`, "ok", "0"},
		{verification.SolverQ, 200, `{"errorId":0,"balance":27.25,"quota_total":444}`, "ok", "27.25"},
		{verification.PigeonW, 200, `{"errorId":0}`, "invalid_response", "0"},
		{verification.SolverQ, 200, `{"errorId":0,"balance":"0"}`, "invalid_response", "27.25"},
		{verification.SolverQ, 200, `{"balance":0}`, "invalid_response", "27.25"},
		{verification.PigeonW, 403, `{"errorCode":"ERROR_ACCOUNT_EXPIRED","errorDescription":"pigeon-test-key"}`, "account_expired", "0"},
		{verification.PigeonW, 403, `{"errorCode":"ERROR_KEY_DENIED_ACCESS"}`, "account_disabled", "0"},
		{verification.PigeonW, 503, `{"errorCode":"ERROR_NO_SLOT_AVAILABLE"}`, "platform_busy", "0"},
		{verification.PigeonW, 503, `{"errorCode":"ERROR_SERVICE_UNAVAILABLE"}`, "platform_unavailable", "0"},
		{verification.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_DAILY_LIMIT","errorDescription":"private","balance":99}`, "daily_limit", "0"},
		{verification.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_RATE_LIMIT"}`, "rpm_limit", "0"},
		{verification.PigeonW, 429, `{"errorId":1,"errorCode":"ERROR_CONCURRENCY_LIMIT"}`, "concurrency_limit", "0"},
		{verification.PigeonW, 429, `{"errorCode":"private","errorDescription":"pigeon-test-key"}`, "rate_limit", "0"},
		{verification.PigeonW, 429, `{"errorCode":"ERROR_RATE_LIMIT"`, "rate_limit", "0"},
		{verification.PigeonW, 429, `{"errorCode":"ERROR_DAILY_LIMIT"}` + strings.Repeat(" ", 32<<10), "rate_limit", "0"},
		{verification.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_TOO_MUCH_REQUESTS","errorDescription":"private","balance":99}`, "site_failure_limit", "27.25"},
		{verification.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS","errorDescription":"solver-test-key"}`, "site_failure_limit", "27.25"},
		{verification.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS"`, "rate_limit", "27.25"},
		{verification.SolverQ, 429, `{"errorCode":"ERROR_TOO_MUCH_REQUESTS"}` + strings.Repeat(" ", 32<<10), "rate_limit", "27.25"},
		{verification.SolverQ, 429, `{"errorCode":"private","errorDescription":"solver-test-key"}`, "rate_limit", "27.25"},
		{verification.SolverQ, 429, `{"errorCode":"ERROR_DAILY_LIMIT"}`, "rate_limit", "27.25"},
		{verification.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_SERVICE_UNAVALIABLE"}`, "platform_unavailable", "27.25"},
		{verification.SolverQ, 200, `{"errorId":1,"errorCode":"ERROR_ZERO_BALANCE","balance":0}`, "insufficient_balance", "27.25"},
		{verification.PigeonW, 401, `{"errorId":0,"balance":99}`, "key_invalid", "0"},
		{verification.SolverQ, 429, "solver-test-key", "rate_limit", "27.25"},
		{verification.PigeonW, 307, "", "redirect", "0"},
		{verification.SolverQ, 0, "", "network", "27.25"},
	} {
		now++
		before := reads
		p, err := c.RefreshVerificationBalance(ctx, tc.id, balanceTransport(func(r *http.Request) (*http.Response, error) {
			reads++
			if r.UserAgent() != "SignPlex-test" || len(r.Cookies()) != 0 {
				t.Error("incorrect shared headers")
			}
			if tc.id == verification.PigeonW {
				if r.URL.String() != "https://cloudflare.pigeonw.com/balance" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+keys[tc.id] || r.Body != nil {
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
		if err != nil || reads-before != 1 || p.LastResult != tc.result || p.LastHTTP != tc.status || p.Snapshot == nil ||
			p.Snapshot.Balance != tc.want || p.TestedAt == nil || *p.TestedAt != now || p.ObservedAt == nil {
			t.Fatalf("%s: unexpected balance result %+v, err %v", tc.id, p, err)
		}
		wantAt := int64(101)
		if tc.id == verification.SolverQ {
			wantAt = 102
			if p.Snapshot.Limits != nil {
				t.Fatal("SolverQ returned PigeonW-only fields")
			}
		} else if p.Snapshot.Limits["quota_total"] != "9007199254740993" || p.Snapshot.Limits["daily_used"] != "0" {
			t.Fatal("precision or zero lost")
		}
		data, _ := json.Marshal(p)
		if *p.ObservedAt != wantAt || bytes.Contains(data, []byte("test-key")) || bytes.Contains(data, []byte("private")) {
			t.Fatal("snapshot time changed or upstream private data escaped")
		}
	}
	p, err := c.UpdateVerificationPlatform(ctx, verification.PigeonW, new(false), nil)
	if err != nil || p.Enabled || !p.HasAPIKey || p.Snapshot == nil {
		t.Fatal("disabling lost the key or snapshot", err)
	}
	if _, err = c.RefreshVerificationBalance(ctx, verification.PigeonW, balanceTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("disabled provider was contacted")
		return nil, nil
	})); !errors.Is(err, ErrPlatformDisabled) {
		t.Fatal(err)
	}
	if p, err = c.UpdateVerificationPlatform(ctx, verification.PigeonW, new(true), nil); err != nil || !p.Enabled || p.Snapshot == nil {
		t.Fatal("could not reuse saved key", err)
	}
	rev := p.Revision
	if p, err = c.UpdateVerificationPlatform(ctx, verification.PigeonW, nil, new(keys[verification.PigeonW])); err != nil || p.Revision != rev || p.Snapshot == nil {
		t.Fatal("saving the same key invalidated its reading", err)
	}
	if p, err = c.UpdateVerificationPlatform(ctx, verification.PigeonW, nil, new("replacement")); err != nil || !p.Enabled || !p.HasAPIKey ||
		p.Revision == rev || p.Snapshot != nil || p.ObservedAt != nil || p.LastResult != "" {
		t.Fatal("replacement retained a previous key's readings", err)
	}
	if p, err = c.ClearVerificationKey(ctx, verification.SolverQ); err != nil || p.Enabled || p.HasAPIKey || p.Snapshot != nil || p.TestedAt != nil {
		t.Fatal("clear retained credential or query data", err)
	}
}

func TestPlatformProbeCannotOverwriteLaterChange(t *testing.T) {
	for _, change := range []string{"disable", "replace", "clear", "newer_probe"} {
		t.Run(change, func(t *testing.T) {
			ctx, c := t.Context(), verificationConfig(t)
			const id = verification.SolverQ
			if _, err := c.UpdateVerificationPlatform(ctx, id, new(true), new("old-key")); err != nil {
				t.Fatal(err)
			}
			// Interleave another administrator's operation between the HTTP send and the writeback.
			_, err := c.RefreshVerificationBalance(ctx, id, balanceTransport(func(*http.Request) (*http.Response, error) {
				var err error
				switch change {
				case "disable":
					_, err = c.UpdateVerificationPlatform(ctx, id, new(false), nil)
				case "replace":
					_, err = c.UpdateVerificationPlatform(ctx, id, nil, new("new-key"))
				case "clear":
					_, err = c.ClearVerificationKey(ctx, id)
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
			if err != nil || len(platforms) != 2 || platforms[0].TestedAt != nil {
				t.Fatal(err)
			}
			p := platforms[1]
			if change == "newer_probe" {
				if p.Snapshot == nil || p.Snapshot.Balance != "12" {
					t.Fatal("newer reading was overwritten")
				}
			} else if p.TestedAt != nil || p.Snapshot != nil || p.Enabled != (change == "replace") || p.HasAPIKey != (change != "clear") {
				t.Fatal("obsolete result survived a configuration change", p)
			}
		})
	}
}
