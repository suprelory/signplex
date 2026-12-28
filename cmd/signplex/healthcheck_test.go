package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReadinessURL(t *testing.T) {
	t.Setenv("SIGNPLEX_LISTEN", "")
	for _, tc := range []struct{ addr, target string }{
		{listenAddress(), "127.0.0.1:8080"},
		{":8090", "127.0.0.1:8090"},
		{"0.0.0.0:80", "127.0.0.1:80"},
		{"[::]:8081", "[::1]:8081"},
		{"[2001:db8::5]:8081", "[2001:db8::5]:8081"},
		{"192.0.2.10:80", "192.0.2.10:80"},
		{"localhost:8090", "localhost:8090"},
	} {
		got, err := readinessURL(tc.addr)
		if err != nil || got != "http://"+tc.target+"/readyz" {
			t.Errorf("readinessURL(%q) = %q, %v", tc.addr, got, err)
		}
	}
}

func TestHealthcheckAgainstRunningServer(t *testing.T) {
	t.Setenv("SIGNPLEX_LISTEN", "127.0.0.1:0")
	t.Setenv("SIGNPLEX_DATA_DIR", t.TempDir())
	t.Setenv("SIGNPLEX_KEY_FILE", "")
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "test-admin")
	t.Setenv("SIGNPLEX_UPDATE_CHECK", "false")
	base, _ := startServer(t)

	dir := t.TempDir()
	t.Setenv("SIGNPLEX_DATA_DIR", dir)
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "")
	t.Setenv("SIGNPLEX_LISTEN", strings.Replace(strings.TrimPrefix(base, "http://"), "127.0.0.1", "0.0.0.0", 1))
	var stderr bytes.Buffer
	if code := entry(t.Context(), []string{"healthcheck"}, io.Discard, &stderr); code != 0 {
		t.Fatalf("healthcheck: %d, %s", code, stderr.String())
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected initialization: %v %v", files, err)
	}
}

func TestHealthcheckRejectsUnexpectedResponses(t *testing.T) {
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "test-admin")
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusServiceUnavailable, "ok\n"},
		{http.StatusOK, "ok\nprivate details"},
		{http.StatusFound, "redirect"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.RequestURI() != "/readyz" ||
				r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("unexpected healthcheck request")
			}
			w.Header().Set("Location", "/redirected")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		t.Setenv("SIGNPLEX_LISTEN", srv.Listener.Addr().String())
		var logs bytes.Buffer
		code := entry(t.Context(), []string{"healthcheck"}, &logs, &logs)
		srv.Close()
		if code != 1 || strings.Contains(logs.String(), tc.body) {
			t.Fatalf("status %d: exit %d, output %q", tc.status, code, logs.String())
		}
	}
	t.Setenv("SIGNPLEX_LISTEN", "invalid")
	if code := entry(t.Context(), []string{"healthcheck"}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("invalid address: exit %d", code)
	}
}

func TestHealthcheckTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if healthcheck(ctx, srv.Listener.Addr().String()) || ctx.Err() != nil {
		t.Fatal("healthcheck did not fail within its own timeout")
	}
}
