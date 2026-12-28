package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func checkProbe(t *testing.T, h http.Handler, path string, want int, body string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	req.RemoteAddr = "127.0.0.1:3000"
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if ctx.Err() != nil || resp.Code != want || resp.Body.String() != body {
		t.Fatalf("GET %s: %d %q, context: %v", path, resp.Code, resp.Body.String(), ctx.Err())
	}
	if resp.Header().Get("Cache-Control") != "no-store" || resp.Header().Get("Set-Cookie") != "" {
		t.Fatalf("unexpected probe headers: %v", resp.Header())
	}
}

func TestProbesKeepAccessBoundaries(t *testing.T) {
	runner := testRunner(t)
	panel := New(runner, "test-admin")
	local := New(runner, "")
	for _, path := range []string{"/healthz", "/readyz"} {
		checkProbe(t, panel, path, 200, "ok\n")
		checkProbe(t, local, path, 200, "ok\n")
		for _, tc := range []struct{ host, peer, forward string }{
			{"panel.example", "127.0.0.1:3000", ""},
			{"localhost", "192.0.2.1:3000", ""},
			{"localhost", "127.0.0.1:3000", "192.0.2.1"},
		} {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+path, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("X-Forwarded-For", tc.forward)
			resp := httptest.NewRecorder()
			local.ServeHTTP(resp, req)
			if resp.Code != http.StatusForbidden {
				t.Fatalf("GET %s with %+v: %d", path, tc, resp.Code)
			}
		}
	}
	resp := httptest.NewRecorder()
	panel.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/overview", nil))
	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated overview: %d", resp.Code)
	}
}

func TestReadinessUsesReadPoolAndRecovers(t *testing.T) {
	runner := testRunner(t)
	h := New(runner, "test-admin")
	writer, err := runner.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	checkProbe(t, h, "/readyz", 200, "ok\n")

	runner.ReadDB.SetMaxOpenConns(1)
	reader, err := runner.ReadDB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	checkProbe(t, h, "/readyz", 503, "unavailable\n")
	checkProbe(t, h, "/healthz", 200, "ok\n")
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	checkProbe(t, h, "/readyz", 200, "ok\n")
}

func TestReadinessRequiresInitializedDatabase(t *testing.T) {
	runner := testRunner(t)
	h := New(runner, "test-admin")
	if _, err := runner.DB.ExecContext(t.Context(), "DELETE FROM settings WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	checkProbe(t, h, "/readyz", 503, "unavailable\n")
	checkProbe(t, h, "/healthz", 200, "ok\n")
	if err := runner.ReadDB.Close(); err != nil {
		t.Fatal(err)
	}
	checkProbe(t, h, "/readyz", 503, "unavailable\n")
	checkProbe(t, h, "/healthz", 200, "ok\n")
}
