package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"signplex/internal/newapi"
)

func TestAccountBalanceScopeAndCredentials(t *testing.T) {
	var requests atomic.Int32
	var eastRates atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.UserAgent() != "Balance-Test/1" {
			t.Error("unexpected method or User-Agent")
		}
		wantUserID := ""
		if r.URL.Path == "/east/api/user/self" {
			wantUserID = "97531"
		}
		if got := r.Header.Get("New-Api-User"); got != wantUserID {
			t.Errorf("%s sent New-Api-User %q, want %q", r.URL.Path, got, wantUserID)
		}
		switch r.URL.Path + " " + r.Header.Get("Authorization") {
		case "/east/api/status ":
			eastRates.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":500000}}`))
		case "/west/api/status ":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":2.5,"quota_display_type":"CNY","usd_exchange_rate":7}}`))
		case "/unpriced/api/status ":
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case "/east/api/user/self Bearer first":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":0,"used_quota":123,"email":"private@example.invalid"}}`))
		case "/east/api/user/self Bearer rotated":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":9223372036854775807}}`))
		case "/west/api/user/self Bearer wallet-only":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"code":"ACCESS_TOKEN_SCOPE_DENIED"}`))
		case "/west/api/user/self Bearer missing":
			_, _ = w.Write([]byte(`{"success":true,"data":{"used_quota":42}}`))
		case "/west/api/user/self Bearer valid", "/unpriced/api/user/self Bearer valid":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":3}}`))
		default:
			t.Error("unexpected site or account on balance request")
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	runner := testRunner(t)
	ctx := t.Context()
	runner.Client = newapi.New(nil, runner.UserAgent)
	if _, err := runner.SetUserAgent(ctx, "Balance-Test/1"); err != nil {
		t.Fatal(err)
	}
	add := func(name, token string, userID int64) (string, string) {
		t.Helper()
		s, err := runner.AddSite(ctx, name, upstream.URL+"/"+name, "UTC", "0 7 * * *", 0, true, "")
		if err != nil {
			t.Fatal(err)
		}
		a, err := runner.AddAccount(ctx, s.ID, "same name", token, "", userID, "")
		if err != nil {
			t.Fatal(err)
		}
		return s.ID, a.ID
	}
	east, a := add("east", "first", 97531)
	west, b := add("west", "wallet-only", 0)
	unpriced, c := add("unpriced", "valid", 0)
	get := func(h http.Handler, site, account string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/v1/sites/"+site+"/accounts/"+account+"/balance", nil)
		r.RemoteAddr = "127.0.0.1:3000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got HTTP %d, want %d", w.Code, want)
		}
		return w
	}
	h := New(runner, "")
	get(New(runner, "admin"), east, a, 401)
	get(h, west, a, 404)
	if requests.Load() != 0 {
		t.Fatal("unauthorized balance lookup reached upstream")
	}
	check := func(site, account, quota, usd, reason string, version int) {
		t.Helper()
		response := get(h, site, account, 200)
		var result struct {
			Quota   json.RawMessage `json:"quota"`
			USD     json.RawMessage `json:"balance_usd"`
			Reason  string          `json:"reason"`
			Version int             `json:"credential_version"`
		}
		decoder := json.NewDecoder(response.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if string(result.Quota) != quota || string(result.USD) != usd || result.Reason != reason || result.Version != version {
			t.Fatalf("unexpected balance response: %+v", result)
		}
	}
	check(east, a, `"0"`, `"0.000000"`, "", 1)
	check(west, b, "null", "null", "scope_denied", 1)
	check(unpriced, c, `"3"`, "null", "quota_rate_unavailable", 1)
	if err := runner.Rotate(ctx, a, "rotated"); err != nil {
		t.Fatal(err)
	}
	check(east, a, `"9223372036854775807"`, `"18446744073709.551614"`, "", 2)
	if eastRates.Load() != 1 {
		t.Fatalf("expected to reuse the east site's conversion rate, got %d lookups", eastRates.Load())
	}
	if err := runner.Rotate(ctx, b, "missing"); err != nil {
		t.Fatal(err)
	}
	check(west, b, "null", "null", "invalid_response", 2)
	if err := runner.Rotate(ctx, b, "valid"); err != nil {
		t.Fatal(err)
	}
	check(west, b, `"3"`, `"1.200000"`, "", 3)
}
