package update

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionParseCompareAndFormat(t *testing.T) {
	valid := []struct {
		raw     string
		display string
		pre     bool
	}{
		{"0.3.6", "v0.3.6", false},
		{"v0.3.6", "v0.3.6", false},
		{"V1.2.3+build.4", "v1.2.3+build.4", false},
		{"0.4.0-rc.1", "v0.4.0-rc.1", true},
		{"v0.4.0-beta.2", "v0.4.0-beta.2", true},
	}
	for _, tc := range valid {
		v, ok := ParseVersion(tc.raw)
		if !ok || v.Prerelease != tc.pre {
			t.Fatalf("ParseVersion(%q) = (%+v, %t), want pre=%t", tc.raw, v, ok, tc.pre)
		}
		if got := FormatDisplay(tc.raw); got != tc.display {
			t.Fatalf("FormatDisplay(%q) = %q, want %q", tc.raw, got, tc.display)
		}
	}

	for _, bad := range []string{"", "dev", "0.0.0", "v0.0.0", "v1.2", "v1.2.3-", "v1.2.3+"} {
		if _, ok := ParseVersion(bad); ok {
			t.Fatalf("ParseVersion(%q) unexpectedly succeeded", bad)
		}
	}
	if got := FormatDisplay("dev"); got != "dev" {
		t.Fatalf("FormatDisplay(dev) = %q", got)
	}
	if got := FormatDisplay(""); got != "dev" {
		t.Fatalf("FormatDisplay('') = %q", got)
	}

	order := []string{
		"v0.3.5",
		"0.3.6",
		"v0.4.0-alpha.1",
		"v0.4.0-beta.1",
		"v0.4.0-beta.2",
		"v0.4.0-beta.10",
		"v0.4.0-rc.1",
		"v0.4.0",
		"v1.0.0",
	}
	for i := 0; i < len(order)-1; i++ {
		cmp, ok := CompareVersions(order[i], order[i+1])
		if !ok || cmp != -1 {
			t.Fatalf("CompareVersions(%q, %q) = (%d, %t), want (-1, true)", order[i], order[i+1], cmp, ok)
		}
		rev, ok := CompareVersions(order[i+1], order[i])
		if !ok || rev != 1 {
			t.Fatalf("CompareVersions(%q, %q) = (%d, %t), want (1, true)", order[i+1], order[i], rev, ok)
		}
	}
	if cmp, ok := CompareVersions("0.3.6", "v0.3.6+abc"); !ok || cmp != 0 {
		t.Fatalf("CompareVersions build metadata = (%d, %t), want (0, true)", cmp, ok)
	}
	if _, ok := CompareVersions("dev", "v0.3.6"); ok {
		t.Fatal("dev should not be comparable")
	}
}

func TestCheckerStablePrereleaseAndETagCaching(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"etag-1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-1"`)
		fmt.Fprint(w, `[
			{"tag_name":"v0.5.0-rc.1","name":"RC 1","body":"rc notes","published_at":"2026-12-12T00:00:00Z","draft":false,"prerelease":true},
			{"tag_name":"v0.5.0","name":"Draft","body":"draft","published_at":"2026-12-12T00:00:00Z","draft":true,"prerelease":false},
			{"tag_name":"v0.4.1","name":"Release 0.4.1","body":"## Highlights\n- Faster","published_at":"2026-12-11T08:30:00Z","draft":false,"prerelease":false},
			{"tag_name":"v0.4.0","name":"Release 0.4.0","body":"older","published_at":"2026-12-10T00:00:00Z","draft":false,"prerelease":false}
		]`)
	}))
	defer srv.Close()

	checker := NewChecker(Options{
		Version:     "0.3.6",
		StartedAt:   now.Add(-time.Hour),
		AutoCheck:   true,
		EndpointURL: srv.URL,
		Client:      srv.Client(),
		Now:         func() time.Time { return now },
	})

	status := checker.Get(t.Context())
	if !status.HasUpdate || status.Comparison != "outdated" || status.CurrentVersion != "v0.3.6" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Release == nil || status.Release.TagName != "v0.4.1" || status.Release.Prerelease {
		t.Fatalf("expected stable release v0.4.1, got %+v", status.Release)
	}
	if status.Release.HTMLURL != "https://github.com/suprelory/SignPlex/releases/tag/v0.4.1" {
		t.Fatalf("unexpected HTMLURL: %s", status.Release.HTMLURL)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// Cached hit within TTL makes no upstream request.
	now = now.Add(30 * time.Minute)
	_ = checker.Get(t.Context())
	if hits.Load() != 1 {
		t.Fatalf("cached Get hit upstream: %d", hits.Load())
	}

	// After TTL, sends If-None-Match and honors 304 without dropping release.
	now = now.Add(31 * time.Minute)
	refreshed := checker.Get(t.Context())
	if hits.Load() != 2 || refreshed.Release == nil || refreshed.Release.TagName != "v0.4.1" || refreshed.LastCheckedAt != now.Unix() {
		t.Fatalf("304 refresh failed: hits=%d status=%+v", hits.Load(), refreshed)
	}

	// Running a prerelease includes prereleases in selection.
	preChecker := NewChecker(Options{
		Version:     "0.4.1-rc.1",
		AutoCheck:   true,
		EndpointURL: srv.URL,
		Client:      srv.Client(),
		Now:         func() time.Time { return now },
	})
	preStatus := preChecker.Get(t.Context())
	if !preStatus.HasUpdate || preStatus.Release == nil || preStatus.Release.TagName != "v0.5.0-rc.1" || !preStatus.Release.Prerelease {
		t.Fatalf("expected prerelease v0.5.0-rc.1, got %+v", preStatus)
	}

	// Dev build does not trigger false update notification.
	devChecker := NewChecker(Options{
		Version:     "dev",
		AutoCheck:   true,
		EndpointURL: srv.URL,
		Client:      srv.Client(),
		Now:         func() time.Time { return now },
	})
	devStatus := devChecker.Get(t.Context())
	if devStatus.HasUpdate || devStatus.Comparison != "unknown" || devStatus.Release == nil || devStatus.Release.TagName != "v0.4.1" {
		t.Fatalf("unexpected dev status: %+v", devStatus)
	}
}

func TestCheckerFailureCachingAndSingleflight(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var mode atomic.Int32 // 0 = ok, 1 = rate limit, 2 = bad json
	var hits atomic.Int32
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			<-gate
		}
		switch mode.Load() {
		case 0:
			fmt.Fprint(w, `[{"tag_name":"v0.4.0","draft":false,"prerelease":false}]`)
		case 1:
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("Retry-After", "1200")
			w.WriteHeader(http.StatusForbidden)
		case 2:
			fmt.Fprint(w, `{"not":"an array"}`)
		}
	}))
	defer srv.Close()

	checker := NewChecker(Options{
		Version:     "0.3.6",
		AutoCheck:   true,
		EndpointURL: srv.URL,
		Client:      srv.Client(),
		Now:         func() time.Time { return now },
	})

	// Concurrent callers coalesce into one upstream request.
	var wg sync.WaitGroup
	results := make([]Status, 5)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = checker.Get(t.Context())
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("concurrent Get hits = %d, want 1", hits.Load())
	}
	for _, s := range results {
		if s.Release == nil || s.Release.TagName != "v0.4.0" {
			t.Fatalf("unexpected coalesced status: %+v", s)
		}
	}

	// Manual check respects cooldown right after an attempt.
	_ = checker.Check(t.Context())
	if hits.Load() != 1 {
		t.Fatalf("manual cooldown did not apply: hits=%d", hits.Load())
	}

	// Failure preserves previous release and caches failure cooldown.
	now = now.Add(10 * time.Second)
	mode.Store(1)
	failed := checker.Check(t.Context())
	if failed.ErrorCode != "rate_limit" || failed.Release == nil || failed.Release.TagName != "v0.4.0" {
		t.Fatalf("expected preserved release with rate_limit, got %+v", failed)
	}
	if failed.NextCheckAt != now.Add(20*time.Minute).Unix() {
		t.Fatalf("unexpected rate-limit NextCheckAt: %d, want %d", failed.NextCheckAt, now.Add(20*time.Minute).Unix())
	}
	// Subsequent Get within failure cooldown does not re-hit upstream.
	_ = checker.Get(t.Context())
	if hits.Load() != 2 {
		t.Fatalf("failure cooldown bypassed: hits=%d", hits.Load())
	}

	// Payload error classification.
	now = now.Add(10 * time.Second)
	mode.Store(2)
	bad := checker.Check(t.Context())
	if bad.ErrorCode != "payload" {
		t.Fatalf("expected payload error, got %+v", bad)
	}
}

func TestCheckerAutoCheckDisabled(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `[{"tag_name":"v0.4.0","draft":false,"prerelease":false}]`)
	}))
	defer srv.Close()

	checker := NewChecker(Options{
		Version:     "0.3.6",
		AutoCheck:   false,
		EndpointURL: srv.URL,
		Client:      srv.Client(),
	})

	// Passive Get never hits upstream when auto-check is disabled.
	passive := checker.Get(t.Context())
	if hits.Load() != 0 || passive.AutoCheck || passive.Release != nil || passive.CurrentVersion != "v0.3.6" {
		t.Fatalf("unexpected passive status: hits=%d status=%+v", hits.Load(), passive)
	}

	// Explicit manual Check still works.
	manual := checker.Check(t.Context())
	if hits.Load() != 1 || !manual.HasUpdate || manual.Release == nil || manual.Release.TagName != "v0.4.0" {
		t.Fatalf("unexpected manual status: hits=%d status=%+v", hits.Load(), manual)
	}

	// Large body truncation preserves valid UTF-8.
	longText := strings.Repeat("更新", MaxBodyBytes/3)
	truncated := truncateUTF8(longText, 10)
	if len(truncated) > 10 || !strings.HasPrefix(longText, truncated) {
		t.Fatalf("bad truncation: %q", truncated)
	}
}
