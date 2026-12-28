package newapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"signplex/internal/outbound"
)

type rateTransport func(*http.Request) (*http.Response, error)

func (f rateTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func rateResponse(status int) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"success":true,"data":{"quota_per_unit":2}}`)),
	}
}

func rateUserAgent(context.Context) (string, error) { return "Rate-Test", nil }

func TestHistoricalRateBackoff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		retry  string
		wait   time.Duration
	}{
		{"outage", 503, "", 10 * time.Second},
		{"rate limit", 429, "45", 45 * time.Second},
		{"HTTP date", 503, "date", time.Minute},
		{"permanent", 403, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				client := New(rateTransport(func(r *http.Request) (*http.Response, error) {
					if calls.Add(1) == 1 {
						resp := rateResponse(tc.status)
						retry := tc.retry
						if retry == "date" {
							retry = time.Now().UTC().Add(tc.wait).Format(http.TimeFormat)
						}
						resp.Header.Set("Retry-After", retry)
						return resp, nil
					}
					return rateResponse(200), nil
				}), rateUserAgent)
				lookup := func() QuotaRate { return client.HistoricalQuotaRate(t.Context(), "http://site.invalid") }
				if lookup().perUSD != nil {
					t.Fatal("unexpected price on failure")
				}
				if tc.wait > 0 {
					time.Sleep(tc.wait - time.Millisecond)
					if lookup().perUSD != nil || calls.Load() != 1 {
						t.Fatal("retried during backoff")
					}
					time.Sleep(time.Millisecond)
				}
				if lookup().perUSD == nil || lookup().perUSD == nil || calls.Load() != 2 {
					t.Fatal("recovery or success cache failed")
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if _, ok := client.quotaRates.Load("\x00http://site.invalid"); ok {
					t.Fatal("expired result retained")
				}
			})
		})
	}
}

func TestLiveFailureDoesNotShortenHistoricalRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		client := New(rateTransport(func(*http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				resp := rateResponse(429)
				resp.Header.Set("Retry-After", "60")
				return resp, nil
			case 2:
				return rateResponse(503), nil
			default:
				return rateResponse(200), nil
			}
		}), rateUserAgent)
		const base = "http://site.invalid"
		ctx := t.Context()
		client.HistoricalQuotaRate(ctx, base)
		client.QuotaRate(ctx, base)
		time.Sleep(30 * time.Second)
		if client.HistoricalQuotaRate(ctx, base).perUSD != nil || calls.Load() != 2 {
			t.Fatal("live failure shortened Retry-After for history")
		}
		time.Sleep(30 * time.Second)
		if client.HistoricalQuotaRate(ctx, base).perUSD == nil || calls.Load() != 3 {
			t.Fatal("history did not recover after Retry-After")
		}
	})
}

func TestHistoricalRateSharesLoadAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		resume := make(chan struct{})
		client := New(rateTransport(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			select {
			case <-resume:
				return rateResponse(200), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}), rateUserAgent)
		ctx, cancel := context.WithCancel(t.Context())
		const base = "http://site.invalid"
		first := make(chan QuotaRate, 1)
		go func() { first <- client.HistoricalQuotaRate(ctx, base) }()
		synctest.Wait()
		others := make(chan QuotaRate, 8)
		for range cap(others) {
			go func() { others <- client.HistoricalQuotaRate(t.Context(), base) }()
		}
		synctest.Wait()
		cancel()
		if (<-first).perUSD != nil {
			t.Fatal("canceled caller received rate")
		}
		close(resume)
		for range cap(others) {
			if (<-others).perUSD == nil {
				t.Fatal("another caller's cancellation lost the rate")
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("concurrent loads %d", calls.Load())
		}
	})
}

func TestHistoricalRateScopeAndLiveRecovery(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, `{"success":true,"data":{"quota_per_unit":2}}`)
	}))
	defer srv.Close()
	client := New(nil, rateUserAgent)
	via := func(key string) *Client {
		return client.Via(outbound.Route{Key: key, Transport: srv.Client().Transport.(*http.Transport)})
	}
	old, current := via("node/1"), via("node/2")
	ctx, base := t.Context(), srv.URL+"/one"
	if old.HistoricalQuotaRate(ctx, base).perUSD != nil || old.HistoricalQuotaRate(ctx, base).perUSD != nil {
		t.Fatal("history failed to fall back to quota")
	}
	if current.HistoricalQuotaRate(ctx, base).perUSD == nil || old.HistoricalQuotaRate(ctx, srv.URL+"/two").perUSD == nil {
		t.Fatal("failure crossed proxy revisions or deployment paths")
	}
	if old.HistoricalQuotaRate(ctx, base).perUSD != nil || calls.Load() != 3 {
		t.Fatal("unrelated success replaced previous backoff")
	}
	if old.QuotaRate(ctx, base).perUSD == nil || old.HistoricalQuotaRate(ctx, base).perUSD == nil || calls.Load() != 4 {
		t.Fatal("history backoff prevented a live refresh")
	}
}
