package siteicon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/outbound"
)

const sampleSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle r="8" cx="16" cy="16"/></svg>`

func TestLogoDiscoveryOrderBySiteKind(t *testing.T) {
	const root, status, settings, brand = "/logo.png", "/app/api/status", "/app/api/v1/settings/public", "/app/brand.svg"
	for _, tc := range []struct {
		kind, rootResponse string
		wantPaths          []string
	}{
		{"anyrouter", "png", []string{root}},
		{"agentrouter", "png", []string{root}},
		{"anyrouter", "missing", []string{root, status, brand}},
		{"agentrouter", "html", []string{root, status, "/app/", brand}},
		{"new-api", "png", []string{status, brand}},
		{"sub2api", "png", []string{settings, brand}},
		{"custom-http", "png", []string{"/app/", brand}},
	} {
		t.Run(tc.kind+"/"+tc.rootResponse, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				if i >= len(tc.wantPaths) || r.URL.Path != tc.wantPaths[i] {
					t.Errorf("request %d was %s, want sequence %v", i+1, r.URL.Path, tc.wantPaths)
					http.NotFound(w, r)
					return
				}
				switch r.URL.Path {
				case root:
					switch tc.rootResponse {
					case "png":
						if err := png.Encode(w, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
							t.Error(err)
						}
					case "missing":
						http.NotFound(w, r)
					case "html":
						_, _ = w.Write([]byte("<html>Home</html>"))
					}
				case status:
					if tc.rootResponse == "html" {
						// A previously rejected image advertised again should be skipped.
						_, _ = w.Write([]byte(`{"success":true,"data":{"logo":"/logo.png"}}`))
					} else {
						_, _ = w.Write([]byte(`{"success":true,"data":{"logo":"brand.svg"}}`))
					}
				case settings:
					_, _ = w.Write([]byte(`{"code":0,"data":{"site_logo":"brand.svg"}}`))
				case "/app/":
					_, _ = w.Write([]byte(`<head><link rel="icon" href="brand.svg"></head>`))
				case brand:
					_, _ = w.Write([]byte(sampleSVG))
				}
			}))
			defer srv.Close()
			img := Fetch(t.Context(), tc.kind, srv.URL+"/app", func(context.Context) (string, error) { return "Test-UA", nil }, outbound.Route{})
			if len(img.Data) == 0 || int(calls.Load()) != len(tc.wantPaths) {
				t.Fatalf("got %d image bytes after %d requests, want %v", len(img.Data), calls.Load(), tc.wantPaths)
			}
		})
	}
}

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
