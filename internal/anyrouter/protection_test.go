package anyrouter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/outbound"
	"signplex/internal/routersession"
)

func TestProtectionCookiesWithSessionAndUserID(t *testing.T) {
	var gets, posts atomic.Int32
	var uaCalls, saves int
	var persisted routersession.State
	requireCookie := func(r *http.Request, name, value string) {
		t.Helper()
		cookie, err := r.Cookie(name)
		if err != nil || cookie.Value != value {
			t.Errorf("incorrect %s cookie", name)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "router.invalid" || r.UserAgent() != "configured-UA" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected authentication or UA")
		}
		switch r.URL.Path {
		case "/panel/login":
			if r.Method != "GET" || r.Header.Get("New-Api-User") != "" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
				t.Error("protection request leaked user identity")
			}
			if _, err := r.Cookie("session"); err == nil {
				t.Error("account session reached public login")
			}
			if gets.Add(1) == 1 {
				if r.Header.Get("Cookie") != "" {
					t.Error("reused stale protection cookies")
				}
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "anonymous-session", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: "edge-cookie", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "cdn_sec_tc", Value: "cdn-cookie", Path: "/"})
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, shieldHTML())
				return
			}
			requireCookie(r, "acw_sc__v2", challengeAnswer)
			requireCookie(r, "acw_tc", "edge-cookie")
			http.SetCookie(w, &http.Cookie{Name: "session", MaxAge: -1, Path: "/"})
			io.WriteString(w, "<html>Login form: <div class='cf-turnstile'></div></html>")
		case "/panel" + ProfilePath:
			if r.Header.Get("Accept") != "application/json" {
				t.Error("profile did not request JSON")
			}
			requireCookie(r, "session", "private-account")
			requireCookie(r, "cdn_sec_tc", "cdn-cookie")
			requireCookie(r, "acw_sc__v2", challengeAnswer)
			if r.Header.Get("New-Api-User") != "123" {
				t.Error("missing profile identity header")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "rotated-account", Path: "/panel"})
			http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: "rotated-edge", Path: "/"})
			fmt.Fprint(w, `{"success":true,"data":{"id":123}}`)
		case "/panel" + SignInPath:
			posts.Add(1)
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("New-Api-User") != "123" || string(body) != "{}" {
				t.Error("incorrect check-in request")
			}
			requireCookie(r, "session", "rotated-account")
			requireCookie(r, "acw_tc", "rotated-edge")
			requireCookie(r, "acw_sc__v2", challengeAnswer)
			requireCookie(r, "cdn_sec_tc", "cdn-cookie")
			fmt.Fprintf(w, `{"ret":1,"data":{"reward":%q}}`, challengeAnswer)
		default:
			t.Error("unexpected path")
		}
	}))
	defer server.Close()
	// A saved Cookie from the previous version may include stale shield state.
	state, err := routersession.ImportCookie("session=private-account; acw_sc__v2=stale; acw_tc=stale")
	if err != nil {
		t.Fatal(err)
	}
	proxyURL, _ := url.Parse(server.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := New("http://router.invalid/panel", outbound.Route{Transport: transport, Key: "selected-proxy"}, Credential{Cookies: state},
		func(context.Context) (string, error) {
			uaCalls++
			if uaCalls > 1 {
				return "changed-UA", nil
			}
			return "configured-UA", nil
		}, time.Now, func(context.Context) *outbound.Failure { return nil },
		func(_ context.Context, state routersession.State) *outbound.Failure {
			saves++
			persisted = state
			return nil
		})
	if code, f := client.PrepareProtection(t.Context()); f != nil || code != 200 {
		t.Fatal(code, f)
	}
	if _, f := client.Profile(t.Context(), 123); f != nil {
		t.Fatal(f)
	}
	receipt, f := client.Submit(t.Context(), 123, SignInPath, "data.reward")
	if f != nil || receipt.Outcome != Accepted || receipt.Reward != nil || gets.Load() != 2 || posts.Load() != 1 {
		t.Fatal(receipt, f, gets.Load(), posts.Load())
	}
	if saves != 1 || strings.Contains(persisted.Encode(), "acw_") || strings.Contains(persisted.Encode(), "cdn_sec_tc") || strings.Contains(persisted.Encode(), "anonymous-session") {
		t.Fatal("protection cookies polluted the saved account session")
	}
}

func TestProtectionBoundedAndNeverReplaysPOST(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status, gets     int
		submit           bool
	}{
		{"unsupported", "<html>acw_sc__v2 unknown variant</html>", "interaction_required", 200, 1, false},
		{"repeating", shieldHTML(), "interaction_required", 200, 3, false},
		{"cloudflare", "<html>cf-chl-challenge</html>", "interaction_required", 403, 1, false},
		{"redirect", "", "redirect", 302, 1, false},
		{"rate limit", shieldHTML(), "rate_limit", 429, 1, false},
		{"API-only", "404 page not found", "", 404, 1, true},
		{"POST challenge", "<html>Login</html>", "", 200, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
					io.WriteString(w, shieldHTML())
					return
				}
				gets.Add(1)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			credential, _ := ParseCredential("session=account")
			client := New(server.URL, outbound.Route{}, credential, func(context.Context) (string, error) { return "test-UA", nil }, time.Now, func(context.Context) *outbound.Failure { return nil }, func(context.Context, routersession.State) *outbound.Failure { return nil })
			_, f := client.PrepareProtection(t.Context())
			if tc.want != "" && (f == nil || f.Code != tc.want) || tc.want == "" && f != nil {
				t.Fatal(f)
			}
			if tc.submit {
				_, f = client.Submit(t.Context(), 1, SignInPath, "data.reward")
				if f == nil || f.Code != "interaction_required" || f.Challenge != "acw_sc__v2" {
					t.Fatal(f)
				}
			}
			if gets.Load() != int32(tc.gets) || posts.Load() > 1 || (!tc.submit && posts.Load() != 0) {
				t.Fatal(gets.Load(), posts.Load())
			}
		})
	}
}
