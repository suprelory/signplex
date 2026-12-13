package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/update"
)

func TestSystemUpdateRequiresAuthAndReportsVersion(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `[{"tag_name":"v0.4.0","name":"v0.4.0","body":"- Update check","published_at":"2026-12-13T10:00:00Z","draft":false,"prerelease":false}]`)
	}))
	defer upstream.Close()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	started := now.Add(-2 * time.Hour)
	runner := testRunner(t)
	runner.Version = "0.3.6"
	runner.StartedAt = started
	runner.UpdateChecker = update.NewChecker(update.Options{
		Version:     "0.3.6",
		StartedAt:   started,
		AutoCheck:   true,
		EndpointURL: upstream.URL,
		Client:      upstream.Client(),
		Now:         func() time.Time { return now },
	})

	protected := New(runner, "secret-token")
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/system/update"},
		{http.MethodPost, "/api/v1/system/update/check"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Host = "127.0.0.1:8080"
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("unauthenticated requests hit upstream %d times", hits.Load())
	}

	handler := New(runner, "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Host = "127.0.0.1:8080"
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d", rec.Code)
	}
	var ov overview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.System.Version != "v0.3.6" || ov.System.RawVersion != "0.3.6" || ov.System.StartedAt != started.Unix() {
		t.Fatalf("unexpected overview system info: %+v", ov.System)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/update", nil)
	req.Host = "127.0.0.1:8080"
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("system update status = %d", rec.Code)
	}
	var status update.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.HasUpdate || status.CurrentVersion != "v0.3.6" || status.Release == nil || status.Release.TagName != "v0.4.0" {
		t.Fatalf("unexpected update status: %+v", status)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits.Load())
	}

	// Manual check after cooldown refreshes cleanly.
	now = now.Add(10 * time.Second)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/system/update/check", nil)
	req.Host = "127.0.0.1:8080"
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || hits.Load() != 2 {
		t.Fatalf("manual check status=%d hits=%d", rec.Code, hits.Load())
	}
}
