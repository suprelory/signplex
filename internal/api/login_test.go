package api

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoginFailureWindow(t *testing.T) {
	f := newSessionFixture("test-admin")
	for range maxFailuresPerIP {
		w := f.call("POST", "/session", `{"token":"invalid"}`, "", nil)
		if w.Code != 401 || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("unexpected failure response %d", w.Code)
		}
	}
	check := func(want string) {
		t.Helper()
		w := f.call("POST", "/session", `{"token":"test-admin"}`, "", nil)
		if w.Code != 429 || w.Header().Get("Retry-After") != want || w.Header().Get("Set-Cookie") != "" || len(f.a.sessions) != 0 {
			t.Fatalf("limited login: %d, retry %q", w.Code, w.Header().Get("Retry-After"))
		}
	}
	check("60")
	f.now = f.now.Add(loginWindow - time.Millisecond)
	check("1")
	f.now = f.now.Add(time.Millisecond)
	f.login(t)
	if len(f.a.failures) != 0 {
		t.Fatal("expired failures retained")
	}
}

func TestLoginGlobalWindowAndSourceLimit(t *testing.T) {
	f := newSessionFixture("test-admin")
	for i := range maxFailuresGlobal {
		addr := netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})
		if _, _, wait := f.a.tryLogin(addr, "invalid"); wait != 0 {
			t.Fatal("source budgets not independent")
		}
	}
	for range 100 {
		if _, _, wait := f.a.tryLogin(netip.MustParseAddr("2001:db8::1"), "invalid"); wait != loginWindow {
			t.Fatal("missing global budget")
		}
	}
	if len(f.a.failures) != maxFailuresGlobal || len(f.a.sessions) != 0 {
		t.Fatal("failure state is not bounded")
	}
	f.now = f.now.Add(loginWindow)
	f.login(t)
}

func TestConcurrentLoginBudgets(t *testing.T) {
	f := newSessionFixture("test-admin")
	var wg sync.WaitGroup
	for range 2 * maxAdminSessions {
		wg.Go(func() {
			f.call("POST", "/session", `{"token":"invalid"}`, "", nil)
		})
	}
	wg.Wait()
	if len(f.a.failures) != maxFailuresPerIP {
		t.Fatal("concurrent failures exceeded the per-source budget")
	}
	f.now = f.now.Add(loginWindow)
	for range 2 * maxAdminSessions {
		wg.Go(func() {
			if w := f.call("POST", "/session", `{"token":"test-admin"}`, "", nil); w.Code != 200 {
				t.Errorf("successful login consumed failure budget: %d", w.Code)
			}
		})
	}
	wg.Wait()
	if len(f.a.sessions) != maxAdminSessions || len(f.a.failures) != 0 {
		t.Fatal("concurrent login exceeded session cap")
	}
}

func TestLoginEvictionRespectsRenewalAndExpiry(t *testing.T) {
	f := newSessionFixture("test-admin")
	first, _ := f.login(t)
	f.now = f.now.Add(time.Second)
	second, _ := f.login(t)
	f.now = f.now.Add(time.Minute)
	for range maxAdminSessions - 2 {
		f.login(t)
	}
	readSessionStatus(t, f.call("POST", "/session/activity", "{}", "", first))
	f.login(t)
	if len(f.a.sessions) != maxAdminSessions || f.call("GET", "/private", "", "", second).Code != 401 || f.call("GET", "/private", "", "", first).Code != 204 {
		t.Fatal("least recently renewed session not evicted")
	}
	f.now = f.now.Add(sessionIdleTTL)
	f.login(t)
	if len(f.a.sessions) != 1 {
		t.Fatal("expired sessions retained")
	}
}

func TestLoginSourceRequiresTrustedPeerAndSingleAddress(t *testing.T) {
	a := newAccess("test-admin")
	a.trustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	for _, tc := range []struct {
		remote, header, want string
	}{
		{"192.0.2.8:1234", "2001:db8::1", "2001:db8::1"},
		{"[::ffff:192.0.2.8]:4567", "::ffff:198.51.100.8", "198.51.100.8"},
		{"192.0.2.8:1234", "invalid", "192.0.2.8"},
		{"192.0.2.8:1234", "198.51.100.8, 192.0.2.1", "192.0.2.8"},
		{"192.0.2.8:1234", "198.51.100.8;198.51.100.9", "192.0.2.8"},
		{"203.0.113.1:1234", "198.51.100.1", "203.0.113.1"},
		{"[::ffff:203.0.113.1]:5678", "", "203.0.113.1"},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/session", nil)
		r.RemoteAddr = tc.remote
		for _, v := range strings.Split(tc.header, ";") {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := a.loginSource(r); got.String() != tc.want {
			t.Errorf("%s via %q: got %s", tc.remote, tc.header, got)
		}
	}
}
