package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
)

func TestSiteIconCacheAndAddressChange(t *testing.T) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"/>`
	var requests atomic.Int32
	var offline atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.UserAgent() != "Icon-Test/1" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect headers on public icon request")
		}
		switch {
		case offline.Load():
			w.WriteHeader(503)
		case strings.HasSuffix(r.URL.Path, "/api/status"):
			_, _ = w.Write([]byte(`{"success":true,"data":{"logo":"brand.svg"}}`))
		case strings.HasSuffix(r.URL.Path, "/brand.svg"):
			_, _ = w.Write([]byte(svg))
		default:
			t.Errorf("unexpected icon request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	runner := testRunner(t)
	ctx := t.Context()
	now := time.Now()
	runner.Store.Now = func() time.Time { return now }
	if _, err := runner.SetUserAgent(ctx, "Icon-Test/1"); err != nil {
		t.Fatal(err)
	}
	site, err := runner.AddSite(ctx, "Brand", upstream.URL+"/first", "UTC", "0 7 * * *", 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	load := func(h http.Handler) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/api/v1/sites/"+site.ID+"/icon", nil)
		r.RemoteAddr = "127.0.0.1:3000"
		r.Header.Set("Cookie", "fixture=local")
		r.Header.Set("Authorization", "Bearer local-fixture")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if res := load(New(runner, "admin")); res.Code != 401 || requests.Load() != 0 {
		t.Fatal("unauthenticated request reached icon discovery")
	}
	h := New(runner, "")
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			res := load(h)
			if res.Code != 200 || res.Body.String() != svg || res.Header().Get("Content-Type") != "image/svg+xml" ||
				!strings.Contains(res.Header().Get("Content-Security-Policy"), "sandbox") {
				t.Errorf("unexpected image: %d %s", res.Code, res.Body.String())
			}
		})
	}
	wg.Wait()
	h = New(runner, "")
	if res := load(h); res.Code != 200 || requests.Load() != 2 {
		t.Fatalf("cached logo caused extra upstream requests: %d", requests.Load())
	}

	now = now.Add(25 * time.Hour)
	offline.Store(true)
	if res := load(h); res.Body.String() != svg || requests.Load() <= 2 {
		t.Fatal("failed refresh did not retain the last good icon")
	}
	moved := upstream.URL + "/second"
	if _, err = runner.EditSite(ctx, site.ID, service.SiteEdit{URL: &moved, AllowHTTP: true}); err != nil {
		t.Fatal(err)
	}
	if res := load(h); res.Code != 204 || res.Body.Len() != 0 {
		t.Fatal("new site address reused the old image")
	}
	count := requests.Load()
	if res := load(h); res.Code != 204 || requests.Load() != count {
		t.Fatal("missing icon was not cached")
	}
	offline.Store(false)
	now = now.Add(16 * time.Minute)
	if res := load(h); res.Body.String() != svg || requests.Load() != count+2 {
		t.Fatal("recovered site icon was not discovered")
	}
}
