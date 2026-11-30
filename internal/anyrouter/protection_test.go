package anyrouter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/outbound"
)

func TestProtectionOnAPIWithTokenAndUserID(t *testing.T) {
	var gets, posts atomic.Int32
	var uaCalls int
	requireCookie := func(r *http.Request, name, value string) {
		t.Helper()
		cookie, err := r.Cookie(name)
		if err != nil || cookie.Value != value {
			t.Errorf("incorrect %s cookie", name)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "router.invalid" || r.UserAgent() != "configured-UA" || r.Header.Get("Authorization") != "Bearer private-access-token" || r.Header.Get("New-Api-User") != "123" {
			t.Error("unexpected authentication, proxy target or UA")
		}
		if _, err := r.Cookie("session"); err == nil {
			t.Error("adopted an authentication cookie")
		}
		switch r.URL.Path {
		case "/panel" + ProfilePath:
			if r.Method != "GET" || r.Header.Get("Accept") != "application/json" {
				t.Error("incorrect profile request")
			}
			if gets.Add(1) == 1 {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "anonymous-session", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: "edge-cookie", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "cdn_sec_tc", Value: "cdn-cookie", Path: "/"})
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, shieldHTML())
				return
			}
			requireCookie(r, "acw_sc__v2", challengeAnswer)
			requireCookie(r, "acw_tc", "edge-cookie")
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "rotated-session", Path: "/panel"})
			http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: "rotated-edge", Path: "/"})
			fmt.Fprint(w, `{"success":true,"data":{"id":123}}`)
		case "/panel" + CheckinPath:
			posts.Add(1)
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || len(body) != 0 {
				t.Error("incorrect check-in request")
			}
			requireCookie(r, "acw_tc", "rotated-edge")
			requireCookie(r, "acw_sc__v2", challengeAnswer)
			requireCookie(r, "cdn_sec_tc", "cdn-cookie")
			fmt.Fprint(w, `{"success":true,"data":{"checkin_date":"2026-11-30","quota_awarded":42}}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer server.Close()
	proxyURL, _ := url.Parse(server.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := New("http://router.invalid/panel", outbound.Route{Transport: transport, Key: "selected-proxy"}, Credential{Token: "private-access-token"},
		func(context.Context) (string, error) {
			uaCalls++
			if uaCalls > 1 {
				return "changed-UA", nil
			}
			return "configured-UA", nil
		}, time.Now, func(context.Context) *outbound.Failure { return nil })
	if _, f := client.Profile(t.Context(), 123); f != nil {
		t.Fatal(f)
	}
	receipt, f := client.Submit(t.Context(), 123)
	if f != nil || receipt.Outcome != Accepted || receipt.Reward == nil || *receipt.Reward != "42" || gets.Load() != 2 || posts.Load() != 1 || uaCalls != 1 {
		t.Fatal(receipt, f, gets.Load(), posts.Load(), uaCalls)
	}
}

func TestProtectionBoundedAndNeverReplaysPOST(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status, calls    int
		submit           bool
	}{
		{"unsupported", "<html>acw_sc__v2 unknown variant</html>", "interaction_required", 200, 1, false},
		{"repeating", shieldHTML(), "interaction_required", 200, 3, false},
		{"cloudflare", "<html>cf-chl-challenge</html>", "interaction_required", 403, 1, false},
		{"redirect", "", "redirect", 302, 1, false},
		{"rate limit", shieldHTML(), "rate_limit", 429, 1, false},
		{"missing API", "404 page not found", "http_error", 404, 1, false},
		{"POST challenge", shieldHTML(), "interaction_required", 200, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := tokenClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if (r.Method == "POST") != tc.submit {
					t.Error("incorrect request method")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			var f *outbound.Failure
			if tc.submit {
				_, f = client.Submit(t.Context(), 71)
			} else {
				_, f = client.Profile(t.Context(), 71)
			}
			if f == nil || f.Code != tc.want || calls.Load() != int32(tc.calls) {
				t.Fatal(f, calls.Load())
			}
			if tc.submit && !f.UncertainWrite {
				t.Fatal("POST challenge lost uncertainty")
			}
		})
	}
}
