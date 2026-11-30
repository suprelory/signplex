package newapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/outbound"
)

type challengeTransport func(*http.Request) (*http.Response, error)

func (f challengeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func challengeResponse(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestPublicStatusACWChallenge(t *testing.T) {
	raw, err := os.ReadFile("../acw/testdata/anyrouter_status.html")
	if err != nil {
		t.Fatal(err)
	}
	var requests, uaCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if r.URL.Path != "/panel/api/status" || r.Header.Get("Authorization") != "" || r.Header.Get("New-Api-User") != "" {
			t.Error("public metadata request leaked authentication or lost the prefix")
		}
		if r.UserAgent() != fmt.Sprintf("status-UA-%d", (n+1)/2) {
			t.Error("User-Agent changed during challenge retries")
		}
		if n%2 == 1 {
			if r.Header.Get("Cookie") != "" {
				t.Error("shield state escaped its request")
			}
			http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: "edge", Path: "/panel"})
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "anonymous", Path: "/"})
			w.WriteHeader(http.StatusForbidden)
			w.Write(raw)
			return
		}
		for name, value := range map[string]string{"acw_tc": "edge", "acw_sc__v2": "6b0ce74aef3e7fd6b44087d94209dca32ed1f590"} {
			if cookie, err := r.Cookie(name); err != nil || cookie.Value != value {
				t.Errorf("missing protection cookie %s", name)
			}
		}
		if _, err := r.Cookie("session"); err == nil {
			t.Error("adopted a public session cookie")
		}
		fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":1000000}}`)
	}))
	defer srv.Close()
	c := New(nil, func(context.Context) (string, error) { return fmt.Sprintf("status-UA-%d", uaCalls.Add(1)), nil })
	for range 2 {
		flags, failure := c.Capabilities(t.Context(), srv.URL+"/panel")
		if failure != nil || !flags.Enabled || flags.Turnstile || flags.HTTP != 200 {
			t.Fatal(flags, failure)
		}
	}
	if requests.Load() != 4 || uaCalls.Load() != 2 {
		t.Fatal("unexpected retry or settings read count")
	}
}

func TestStatusChallengeRetryBoundaries(t *testing.T) {
	raw, err := os.ReadFile("../acw/testdata/anyrouter_status.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, code string
		status, requests   int
		body               []byte
	}{
		{"repeating", "GET", "interaction_required", 200, 3, raw},
		{"POST", "POST", "interaction_required", 200, 1, raw},
		{"unknown", "GET", "interaction_required", 403, 1, []byte("<html>acw_sc__v2 unsupported</html>")},
		{"limited", "GET", "rate_limit", 429, 1, raw},
		{"unavailable", "GET", "remote_unavailable", 503, 1, raw},
		{"redirect", "GET", "redirect", 302, 1, raw},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Location", "/different")
				w.WriteHeader(tc.status)
				w.Write(tc.body)
			}))
			defer srv.Close()
			c := New(nil, func(context.Context) (string, error) { return "test-UA", nil })
			_, _, failure := c.requestData(t.Context(), tc.method, srv.URL+"/api/status", Credentials{})
			if failure == nil || failure.Code != tc.code || requests.Load() != int32(tc.requests) {
				t.Fatal(failure, requests.Load())
			}
			if tc.method == "POST" && (!failure.UncertainWrite || failure.Challenge != "acw_sc__v2") {
				t.Fatal("POST challenge did not preserve the uncertain submission", failure)
			}
		})
	}
}

func TestStatusChallengeKeepsSelectedProxy(t *testing.T) {
	raw, err := os.ReadFile("../acw/testdata/anyrouter_status.html")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	rt := challengeTransport(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		if requests.Load() == 1 {
			return challengeResponse(req, string(raw)), nil
		}
		return challengeResponse(req, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false}}`), nil
	})
	c := New(nil, func(context.Context) (string, error) { return "test-UA", nil }).Via(outbound.Route{Transport: rt, Key: "selected-proxy"})
	if _, f := c.Capabilities(t.Context(), "https://router.invalid"); f != nil || requests.Load() != 2 {
		t.Fatal(f)
	}
}
