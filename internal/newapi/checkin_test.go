package newapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatusFallbackAndValidation(t *testing.T) {
	const day = "2026-12-01"
	const unknown = `{"success":true,"data":{"private-response-value":true}}`
	const checked = `{"success":true,"data":{"checked_in":true}}`
	const monthly = `{"checked_in_today":false,"records":[]}`
	loc := time.FixedZone("UTC+8", 8*3600)
	today := time.Date(2026, 11, 30, 16, 1, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, body, bare        string
		http                    int
		code, detail, challenge string
		matched, historical     bool
	}{
		{name: "flat_current_in_site_timezone", body: checked, matched: true},
		{name: "unknown_try_bare", body: unknown, bare: checked, matched: true},
		{name: "missing_data_try_bare", body: `{"success":true}`, bare: checked, matched: true},
		{name: "both_unrecognized", body: unknown, bare: unknown, code: "invalid_response", detail: "未找到 data.stats 或 data.checked_in"},
		{name: "missing_history", body: unknown, historical: true, code: "invalid_response", detail: "未找到"},
		{name: "boolean_for_yesterday", body: checked, historical: true, code: "date_mismatch", detail: "只表示站点当日状态"},
		{name: "compatible_schemas", body: `{"success":true,"data":{"checked_in":false,"stats":` + monthly + `}}`},
		{name: "opposite_booleans", body: `{"success":true,"data":{"checked_in":true,"stats":` + monthly + `}}`, code: "invalid_response", detail: "冲突"},
		{name: "flat_false_with_record", body: `{"success":true,"data":{"checked_in":false,"stats":{"checked_in_today":false,"records":[{"checkin_date":"2026-12-01"}]}}}`, code: "invalid_response", detail: "冲突"},
		{name: "historical_record_over_today", body: `{"success":true,"data":{"checked_in":false,"stats":{"checked_in_today":false,"records":[{"checkin_date":"2026-12-01"}]}}}`, historical: true, matched: true},
		{name: "string", body: `{"success":true,"data":{"checked_in":"private-response-value"}}`, code: "invalid_response", detail: "data.checked_in 应为布尔值，收到字符串"},
		{name: "null", body: `{"success":true,"data":{"checked_in":null}}`, code: "invalid_response", detail: "data.checked_in 应为布尔值，收到null"},
		{name: "object", body: `{"success":true,"data":{"checked_in":{"private-response-value":1}}}`, code: "invalid_response", detail: "data.checked_in 应为布尔值，收到对象"},
		{name: "partial_monthly", body: `{"success":true,"data":{"checked_in":false,"stats":{"checked_in_today":false}}}`, code: "invalid_response", detail: "缺少 data.stats.records"},
		{name: "bad_date", body: `{"success":true,"data":{"stats":{"checked_in_today":true,"records":[{"checkin_date":"private-response-value"}]}}}`, code: "invalid_response", detail: "data.stats.records[].checkin_date 应为有效日期"},
		{name: "invalid_json", body: "<html>private-response-value</html>", code: "invalid_response", detail: "不是有效的 JSON"},
		{name: "business_failure", body: `{"success":false,"message":"private-response-value"}`, code: "business_error"},
		{name: "interaction", body: `{"success":false,"message":"Turnstile token is empty"}`, code: "interaction_required", challenge: "turnstile"},
		{name: "translated_error", http: 400, body: `{"success":false,"message":"Turnstile 校验失败，请刷新重试！"}`, code: "interaction_required", challenge: "turnstile"},
		{name: "turnstile_html", http: 403, body: `<html><div class="cf-turnstile"></div></html>`, code: "interaction_required", challenge: "turnstile"},
		{name: "service_unavailable_challenge", http: 503, body: `<html><div class="cf-turnstile"></div></html>`, code: "interaction_required", challenge: "turnstile"},
		{name: "service_unavailable", http: 503, body: `<html>temporarily unavailable</html>`, code: "remote_unavailable"},
		{name: "generic_cloudflare", http: 403, body: `<html><div class="cf-chl-test"></div></html>`, code: "forbidden"},
		{name: "plain_forbidden", http: 403, body: `{}`, code: "forbidden"},
		{name: "other_captcha", body: `{"success":false,"message":"CAPTCHA required"}`, code: "business_error"},
		{name: "unauthorized", body: unknown, http: 401, code: "auth_invalid"},
		{name: "rate_limited", body: unknown, http: 429, code: "rate_limit"},
		{name: "missing_route", body: unknown, http: 404, code: "http_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := reads.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/prefix"+CheckinPath || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("unexpected status request")
				}
				if call == 1 {
					if r.URL.RawQuery != "month=2026-12" {
						t.Errorf("unexpected month %q", r.URL.RawQuery)
					}
					if tc.http != 0 {
						w.WriteHeader(tc.http)
					}
					io.WriteString(w, tc.body)
					return
				}
				if call != 2 || tc.bare == "" || r.URL.RawQuery != "" {
					t.Errorf("unexpected fallback %q", r.URL.RawQuery)
				}
				io.WriteString(w, tc.bare)
			}))
			defer srv.Close()
			now := today
			if tc.historical {
				now = now.AddDate(0, 0, 1)
			}
			c := New(nil, func(context.Context) (string, error) { return "Test", nil })
			s, f := c.Status(t.Context(), srv.URL+"/prefix", Credentials{Token: "test-token"}, day, loc, func() time.Time { return now })
			endpoint, count := CheckinPath+"?month=2026-12", int32(1)
			if tc.bare != "" {
				endpoint, count = CheckinPath, 2
			}
			httpCode := tc.http
			if httpCode == 0 {
				httpCode = 200
			}
			if s.Endpoint != endpoint || s.HTTP != httpCode || reads.Load() != count {
				t.Fatalf("status %+v, requests %d", s, reads.Load())
			}
			if tc.code != "" {
				if f == nil || f.Code != tc.code || f.HTTP != httpCode || f.Challenge != tc.challenge || !strings.Contains(f.Detail, tc.detail) || strings.Contains(f.Detail, "private-response-value") {
					t.Fatalf("unexpected failure %+v", f)
				}
			} else if f != nil || (s.Match != nil) != tc.matched || s.Match != nil && s.Match.Day != day {
				t.Fatalf("status %+v, failure %+v", s, f)
			}
		})
	}
}
