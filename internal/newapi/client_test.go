package newapi

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestUserAgentChangesOnReusedHTTP2Client(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("expected HTTP/2, got %s", r.Proto)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": r.UserAgent()})
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	var agent string
	client := New(srv.Client().Transport, func(context.Context) (string, error) { return agent, nil })
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		agent = "Test-" + method + "/1.0"
		var received string
		_, failure := client.request(t.Context(), method, srv.URL, Credentials{}, &received)
		if failure != nil || received != agent {
			t.Fatalf("%s User-Agent = %q, expected %q, failure %v", method, received, agent, failure)
		}
	}
}

func TestBalanceUSDRateValidationAndExpiry(t *testing.T) {
	var rate atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":` + rate.Load().(string) + `}}`))
	}))
	defer srv.Close()
	client := New(nil, func(context.Context) (string, error) { return "Test/1", nil })
	for _, raw := range []string{"null", "0", "-1", `"invalid"`, "1e400"} {
		rate.Store(raw)
		if _, ok := client.QuotaRate(t.Context(), srv.URL).USD(big.NewInt(1)); ok {
			t.Fatalf("accepted invalid quota_per_unit %s", raw)
		}
	}
	rate.Store("1.25e7")
	if usd, ok := client.QuotaRate(t.Context(), srv.URL).USD(big.NewInt(-1)); !ok || usd != "-0.00000008" {
		t.Fatalf("one negative quota converted to %q", usd)
	}
	key := "\x00" + srv.URL
	previous, _ := client.quotaRates.Load(key)
	expired := previous.(cachedQuotaRate)
	expired.expiresAt = time.Time{}
	client.quotaRates.Store(key, expired)
	rate.Store("2.5")
	if usd, ok := client.QuotaRate(t.Context(), srv.URL).USD(big.NewInt(10)); !ok || usd != "4.000000" {
		t.Fatalf("updated rate converted ten quota to %q", usd)
	}
}
