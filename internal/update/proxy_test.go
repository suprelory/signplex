package update

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

// net/http caches environment proxy settings on first use. Isolate each
// case from the developer's environment and from other tests in this package.
func TestCheckerEnvironmentProxy(t *testing.T) {
	const helper = "SIGNPLEX_TEST_UPDATE_DIAL"
	if want := os.Getenv(helper); want != "" {
		// Keep the checker's normal client and proxy lookup. Capture the
		// selected TCP target without resolving or contacting any host.
		var calls atomic.Int32
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
			calls.Add(1)
			if addr != want {
				t.Errorf("dial target %q, want %q", addr, want)
			}
			return nil, errors.New("offline test")
		}
		http.DefaultTransport = tr
		now := time.Unix(1800000000, 0)
		c := NewChecker(Options{AutoCheck: true, Now: func() time.Time { return now }})
		first := c.Get(t.Context())
		if first.ErrorCode != "network" || first.NextCheckAt != now.Add(FailureTTL).Unix() {
			t.Fatal("unexpected update failure or retry time")
		}
		c.Get(t.Context())
		if calls.Load() != 1 {
			t.Fatalf("got %d dials during failure cooldown", calls.Load())
		}
		return
	}

	for _, tc := range []struct{ name, proxy, exclude, want string }{
		{"direct", "", "", "api.github.com:443"},
		{"proxy", "http://proxy.invalid:8080", "internal.invalid", "proxy.invalid:8080"},
		{"excluded", "http://proxy.invalid:8080", "localhost,api.github.com", "api.github.com:443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCheckerEnvironmentProxy$")
			cmd.Env = append(os.Environ(), "http_proxy=", "https_proxy=", "no_proxy=", "HTTP_PROXY=",
				"HTTPS_PROXY="+tc.proxy, "NO_PROXY="+tc.exclude, helper+"="+tc.want)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func TestCheckerDefaultTimeoutAndRedirects(t *testing.T) {
	c := NewChecker(Options{})
	if c.client.Timeout != 10*time.Second {
		t.Fatalf("timeout %v", c.client.Timeout)
	}
	original, err := http.NewRequest(http.MethodGet, c.endpointURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target   string
		previous int
		allowed  bool
	}{
		{"https://api.github.com/next", 1, true},
		{"http://api.github.com/next", 1, false},
		{"https://other.invalid/next", 1, false},
		{"https://api.github.com/next", 3, false},
	} {
		req, err := http.NewRequest(http.MethodGet, tc.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		via := []*http.Request{original, original, original}
		if err := c.client.CheckRedirect(req, via[:tc.previous]); (err == nil) != tc.allowed {
			t.Errorf("redirect to %s after %d requests: %v", tc.target, tc.previous, err)
		}
	}
}
