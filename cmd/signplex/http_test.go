package main

import (
	"bytes"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

func TestHTTPOptions(t *testing.T) {
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "")
	t.Setenv("SIGNPLEX_SECURE_COOKIE", "")
	t.Setenv("SIGNPLEX_ACCESS_LOG", "")
	opts, err := httpOptions(io.Discard)
	if err != nil || opts.SecureCookie || len(opts.TrustedProxies) != 0 || opts.AccessLog != nil {
		t.Fatal(opts, err)
	}
	t.Setenv("SIGNPLEX_ACCESS_LOG", "invalid")
	if _, err := httpOptions(io.Discard); err == nil || !strings.Contains(err.Error(), "SIGNPLEX_ACCESS_LOG") {
		t.Fatal("invalid access log setting accepted")
	}
	t.Setenv("SIGNPLEX_ACCESS_LOG", "true")
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "127.0.0.1, ::1, 192.0.2.0/24, 2001:db8::/64")
	t.Setenv("SIGNPLEX_SECURE_COOKIE", "ON")
	opts, err = httpOptions(io.Discard)
	if err != nil || !opts.SecureCookie || len(opts.TrustedProxies) != 4 || opts.AccessLog == nil {
		t.Fatal(opts, err)
	}
	for i, want := range []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24", "2001:db8::/64"} {
		if opts.TrustedProxies[i] != netip.MustParsePrefix(want) {
			t.Error("unexpected proxy prefix", i)
		}
	}
	for _, invalid := range []string{"example.invalid", "127.0.0.1,", "0.0.0.0/0", "::/0", "10.1.0.1/33", "::1%unknown"} {
		t.Setenv("SIGNPLEX_TRUSTED_PROXIES", invalid)
		if _, err := httpOptions(io.Discard); err == nil || !strings.Contains(err.Error(), "SIGNPLEX_TRUSTED_PROXIES") {
			t.Error("accepted invalid proxy configuration", invalid)
		}
	}
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "")
	t.Setenv("SIGNPLEX_SECURE_COOKIE", "sometimes")
	if _, err := httpOptions(io.Discard); err == nil || !strings.Contains(err.Error(), "SIGNPLEX_SECURE_COOKIE") {
		t.Fatal("accepted invalid cookie configuration")
	}
}

func TestPanelBehindTrustedProxy(t *testing.T) {
	t.Setenv("SIGNPLEX_DATA_DIR", t.TempDir())
	t.Setenv("SIGNPLEX_KEY_FILE", "")
	t.Setenv("SIGNPLEX_LISTEN", "127.0.0.1:0")
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "test-admin")
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "127.0.0.1")
	t.Setenv("SIGNPLEX_SECURE_COOKIE", "false")
	t.Setenv("SIGNPLEX_LOG_LEVEL", "WARN")
	t.Setenv("SIGNPLEX_ACCESS_LOG", "true")
	t.Setenv("SIGNPLEX_UPDATE_CHECK", "false")
	base, stop := startServer(t)
	defer stop()
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		req, err := http.NewRequestWithContext(t.Context(), method, base+"/api/v1/session", strings.NewReader(`{"token":"test-admin"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		cookies := resp.Cookies()
		if resp.StatusCode/100 != 2 || resp.Header.Get("X-Request-ID") == "" || len(cookies) != 1 || !cookies[0].Secure {
			t.Fatalf("%s: missing request ID or secure cookie, status %d", method, resp.StatusCode)
		}
	}
}

func TestTrustedProxyRequiresManagementToken(t *testing.T) {
	t.Setenv("SIGNPLEX_LISTEN", "127.0.0.1:0")
	t.Setenv("SIGNPLEX_DATA_DIR", t.TempDir())
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "")
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "127.0.0.1")
	var log bytes.Buffer
	if code := entry(t.Context(), nil, io.Discard, &log); code != 1 || !strings.Contains(log.String(), "SIGNPLEX_ADMIN_TOKEN") {
		t.Fatal("missing token should fail at startup", log.String())
	}
}
