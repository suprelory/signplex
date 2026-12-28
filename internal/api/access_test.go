package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type sessionFixture struct {
	a       *access
	now     time.Time
	handler http.Handler
}

func newSessionFixture(token string) *sessionFixture {
	f := &sessionFixture{a: newAccess(token), now: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}
	f.a.now = func() time.Time { return f.now }
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/session", f.a.login)
	mux.HandleFunc("GET /api/v1/session", f.a.session)
	mux.HandleFunc("DELETE /api/v1/session", f.a.logout)
	mux.HandleFunc("POST /api/v1/session/activity", f.a.activity)
	mux.Handle("/api/v1/private", f.a.require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	f.handler = f.a.guardHost(http.NewCrossOriginProtection().Handler(mux))
	return f
}

func (f *sessionFixture) call(method, path, body, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://localhost/api/v1"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func readSessionStatus(t *testing.T, w *httptest.ResponseRecorder) sessionStatus {
	t.Helper()
	var status sessionStatus
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil {
		t.Fatalf("invalid session response: %d %s", w.Code, w.Body.String())
	}
	return status
}

func (f *sessionFixture) login(t *testing.T) (*http.Cookie, sessionStatus) {
	t.Helper()
	w := f.call("POST", "/session", `{"token":"test-admin"}`, "https://localhost", nil)
	status := readSessionStatus(t, w)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("login must issue one session cookie")
	}
	return cookies[0], status
}

func TestAdminSessionActivityAndReadOnlyChecks(t *testing.T) {
	f := newSessionFixture("test-admin")
	start := f.now
	cookie, status := f.login(t)
	if !status.Authenticated || !status.Protected || status.ServerTime != start.Unix() ||
		status.ExpiresAt != start.Add(12*time.Hour).Unix() || status.AbsoluteExpiresAt != start.Add(7*24*time.Hour).Unix() || status.RenewAfterSeconds != 60 {
		t.Fatalf("incorrect initial deadlines: %+v", status)
	}
	if cookie.MaxAge != 7*24*60*60 || !cookie.Expires.Equal(start.Add(7*24*time.Hour)) ||
		!cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/api/v1" || cookie.Value == "test-admin" {
		t.Fatalf("incorrect session cookie: %+v", cookie)
	}
	f.now = start.Add(8 * time.Hour)
	for _, method := range []string{"GET", "POST"} {
		w := f.call(method, "/private", "", "", cookie)
		if w.Code != 204 || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("ordinary requests must only validate the session")
		}
	}
	checked := readSessionStatus(t, f.call("GET", "/session", "", "", cookie))
	if checked.ExpiresAt != status.ExpiresAt {
		t.Fatal("session checks renewed an idle session")
	}
	w := f.call("POST", "/session/activity", `{"last_active_at":9999999999}`, "https://localhost", cookie)
	renewed := readSessionStatus(t, w)
	if renewed.ExpiresAt != start.Add(20*time.Hour).Unix() || renewed.AbsoluteExpiresAt != status.AbsoluteExpiresAt || renewed.RenewAfterSeconds != 60 || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("activity must renew from server time without rewriting cookies: %+v", renewed)
	}
	f.now = f.now.Add(59*time.Second + 500*time.Millisecond)
	throttled := readSessionStatus(t, f.call("POST", "/session/activity", "{}", "", cookie))
	if throttled.ExpiresAt != renewed.ExpiresAt || throttled.RenewAfterSeconds != 1 {
		t.Fatalf("renewal interval was not enforced: %+v", throttled)
	}
	f.now = f.now.Add(500 * time.Millisecond)
	next := readSessionStatus(t, f.call("POST", "/session/activity", "{}", "", cookie))
	if next.ExpiresAt != f.now.Add(12*time.Hour).Unix() {
		t.Fatal("activity at the renewal boundary must extend the session")
	}
}

func TestAdminSessionIdleExpiryCannotBeRevived(t *testing.T) {
	f := newSessionFixture("test-admin")
	cookie, _ := f.login(t)
	start := f.now
	for hour := 1; hour <= 12; hour++ {
		f.now = start.Add(time.Duration(hour) * time.Hour)
		status := readSessionStatus(t, f.call("GET", "/session", "", "", cookie))
		if status.Authenticated != (hour < 12) {
			t.Fatalf("idle expiry boundary is incorrect at hour %d", hour)
		}
	}
	for _, c := range []*http.Cookie{cookie, nil, {Name: sessionCookie, Value: "unknown"}} {
		w := f.call("POST", "/session/activity", "{}", "", c)
		if w.Code != 401 || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("an absent or expired session must not be revived or write a cookie")
		}
	}
	if len(f.a.sessions) != 0 {
		t.Fatal("expired session was not removed")
	}
}

func TestAdminSessionAbsoluteExpiryAndRestart(t *testing.T) {
	f := newSessionFixture("test-admin")
	cookie, initial := f.login(t)
	start := f.now
	for hour := 11; hour < 7*24; hour += 11 {
		f.now = start.Add(time.Duration(hour) * time.Hour)
		status := readSessionStatus(t, f.call("POST", "/session/activity", "{}", "", cookie))
		if status.ExpiresAt > initial.AbsoluteExpiresAt || !status.Authenticated || status.AbsoluteExpiresAt != initial.AbsoluteExpiresAt {
			t.Fatal("activity changed the absolute login deadline")
		}
	}
	if newSessionFixture("test-admin").call("GET", "/private", "", "", cookie).Code != 401 {
		t.Fatal("a restarted server must reject the previous in-memory session")
	}
	f.now = start.Add(7 * 24 * time.Hour)
	if f.call("POST", "/session/activity", "{}", "", cookie).Code != 401 {
		t.Fatal("continuous activity bypassed the absolute expiry boundary")
	}
}

func TestAdminSessionActivityOriginAndUnprotectedMode(t *testing.T) {
	f := newSessionFixture("test-admin")
	cookie, initial := f.login(t)
	f.now = f.now.Add(time.Hour)
	if f.call("POST", "/session/activity", "{}", "https://other.example", cookie).Code != 403 {
		t.Fatal("cross-origin activity must be rejected")
	}
	if status := readSessionStatus(t, f.call("GET", "/session", "", "", cookie)); status.ExpiresAt != initial.ExpiresAt {
		t.Fatal("rejected activity renewed the session")
	}
	local := newSessionFixture("")
	w := local.call("POST", "/session/activity", "{}", "", nil)
	status := readSessionStatus(t, w)
	if !status.Authenticated || status.Protected || status.ExpiresAt != 0 || w.Header().Get("Set-Cookie") != "" || len(local.a.sessions) != 0 {
		t.Fatal("local unprotected access must not create a managed session")
	}
}

func TestSessionCookiePolicy(t *testing.T) {
	runner := testRunner(t)
	for _, tc := range []struct {
		name, url, origin, remote string
		proto                     []string
		force, secure             bool
	}{
		{"local HTTP", "http://localhost", "", "127.0.0.1:1", nil, false, false},
		{"TLS", "https://localhost", "", "127.0.0.1:1", []string{"http"}, false, true},
		{"HTTPS origin", "http://localhost", "https://localhost", "127.0.0.1:1", nil, false, true},
		{"trusted HTTPS", "http://localhost", "", "192.0.2.1:1", []string{"https"}, false, true},
		{"trusted HTTP", "http://localhost", "", "192.0.2.1:1", []string{"http"}, false, false},
		{"untrusted", "http://localhost", "", "192.0.2.2:1", []string{"https"}, false, false},
		{"ambiguous", "http://localhost", "", "192.0.2.1:1", []string{"https", "http"}, false, false},
		{"chain", "http://localhost", "", "192.0.2.1:1", []string{"https, http"}, false, false},
		{"forced", "http://localhost", "", "127.0.0.1:1", nil, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewWithOptions(runner, "test-admin", Options{SecureCookie: tc.force, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}})
			var cookie *http.Cookie
			for _, method := range []string{"POST", "DELETE"} {
				r := httptest.NewRequest(method, tc.url+"/api/v1/session", strings.NewReader(`{"token":"test-admin"}`))
				r.RemoteAddr = tc.remote
				r.Header.Set("Content-Type", "application/json")
				if tc.origin != "" {
					r.Header.Set("Origin", tc.origin)
				}
				for _, proto := range tc.proto {
					r.Header.Add("X-Forwarded-Proto", proto)
				}
				if cookie != nil {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				cookies := w.Result().Cookies()
				if len(cookies) != 1 || (method == "POST" && w.Code != 200) || (method == "DELETE" && w.Code != 204) {
					t.Fatalf("%s: status %d, cookies %d", method, w.Code, len(cookies))
				}
				cookie = cookies[0]
				if cookie.Secure != tc.secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/api/v1" || (method == "DELETE") != (cookie.MaxAge < 0) {
					t.Errorf("%s: incorrect cookie attributes", method)
				}
			}
		})
	}
}

func TestAdminSessionConcurrentLogoutAndActivity(t *testing.T) {
	for range 20 {
		f := newSessionFixture("test-admin")
		cookie, _ := f.login(t)
		f.now = f.now.Add(time.Hour)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := f.call("POST", "/session/activity", "{}", "", cookie)
				if (w.Code != 200 && w.Code != 401) || w.Header().Get("Set-Cookie") != "" {
					t.Error("activity must never rewrite a login/logout cookie")
				}
			}()
		}
		w := f.call("DELETE", "/session", "", "", cookie)
		wg.Wait()
		cookies := w.Result().Cookies()
		if w.Code != 204 || len(cookies) != 1 || cookies[0].MaxAge != -1 || f.call("GET", "/private", "", "", cookie).Code != 401 || len(f.a.sessions) != 0 {
			t.Fatal("a concurrent activity request resurrected a logged-out session")
		}
	}
}
