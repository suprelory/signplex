package siteicon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/outbound"
)

const sampleSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle r="8" cx="16" cy="16"/></svg>`

func TestDiscoverPageIconsRelativeToFinalDocument(t *testing.T) {
	var external atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { external.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Test-UA" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected icon request headers")
		}
		switch r.URL.Path {
		case "/app/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"logo":"private-logo"}}`))
		case "/app/private-logo":
			http.Redirect(w, r, other.URL+"/logo.svg", 302)
		case "/app/":
			http.Redirect(w, r, "/app/home/index.html", 302)
		case "/app/home/index.html":
			_, _ = w.Write([]byte(`<html><head><link rel="apple-touch-icon" href="unused.png">
				<link href="missing" rel="icon"><LINK HREF="brand.svg?a=1&amp;b=2" REL="SHORTCUT ICON">
				<base href="../assets/"></head></html>`))
		case "/app/assets/missing":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("<html>not an icon</html>"))
		case "/app/assets/brand.svg":
			if r.URL.Query().Get("b") != "2" {
				t.Error("icon URL was not resolved correctly")
			}
			_, _ = w.Write([]byte(sampleSVG))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	img := Fetch(t.Context(), "new-api", srv.URL+"/app", func(context.Context) (string, error) { return "Test-UA", nil }, outbound.Route{})
	if img.Type != "image/svg+xml" || string(img.Data) != sampleSVG || external.Load() != 0 {
		t.Fatalf("icon type %q, size %d, cross-origin private requests %d", img.Type, len(img.Data), external.Load())
	}
}

func TestInlineLogoAndConventionalFallback(t *testing.T) {
	inline := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(sampleSVG))
	for _, tc := range []struct {
		name string
		logo string
	}{
		{"inline", inline},
		{"default favicon", ""},
		{"oversized logo", "/too-large"},
		{"truncated PNG", "/broken.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fallback atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix/api/status":
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]string{"logo": tc.logo}})
				case "/too-large":
					_, _ = w.Write([]byte(sampleSVG + strings.Repeat(" ", maxImageBytes)))
				case "/broken.png":
					_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
				case "/favicon.ico":
					fallback.Add(1)
					_, _ = w.Write([]byte(sampleSVG))
				default:
					_, _ = w.Write([]byte("<html><body>Single page app</body></html>"))
				}
			}))
			defer srv.Close()
			img := Fetch(t.Context(), "new-api", srv.URL+"/prefix", func(context.Context) (string, error) { return "Test-UA", nil }, outbound.Route{})
			if img.Type != "image/svg+xml" || string(img.Data) != sampleSVG || (fallback.Load() == 0) != (tc.name == "inline") {
				t.Fatalf("icon type %q, size %d, fallback requests %d", img.Type, len(img.Data), fallback.Load())
			}
		})
	}
}
