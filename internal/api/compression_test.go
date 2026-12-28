package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func compressionRequest(h http.Handler, method, path, accept string, headers http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Accept-Encoding", accept)
	for key, values := range headers {
		for _, value := range values {
			r.Header.Add(key, value)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decodedBody(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("missing gzip encoding")
	}
	reader, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type countingAssetFS struct {
	fstest.MapFS
	reads atomic.Int32
}

func (f *countingAssetFS) ReadFile(name string) ([]byte, error) {
	f.reads.Add(1)
	return f.MapFS.ReadFile(name)
}

func TestStaticGzipVariants(t *testing.T) {
	const source = "console.log('example')"
	modTime := time.Unix(123456, 0)
	files := &countingAssetFS{MapFS: fstest.MapFS{
		"assets/app.js":     {Data: []byte(source), ModTime: modTime},
		"assets/main.css":   {Data: []byte("body {}")},
		"assets/font.woff2": {Data: []byte("font")},
		"mark.svg":          {Data: []byte("<svg/>")},
		"index.html":        {Data: []byte("<html></html>")},
	}}
	h := compressedFiles(files)
	// Concurrent cold requests for different query strings share one stored representation.
	const clients = 12
	replies := make(chan *httptest.ResponseRecorder, clients)
	for i := range clients {
		go func() {
			replies <- compressionRequest(h, "GET", "/assets/app.js?v="+strconv.Itoa(i), "br, GZip;q=0.7", nil)
		}()
	}
	for range clients {
		w := <-replies
		if w.Code != 200 || w.Header().Get("Vary") != "Accept-Encoding" || decodedBody(t, w) != source {
			t.Error("wrong compressed representation")
		}
	}
	if got := files.reads.Load(); got != 1 {
		t.Fatalf("read source %d times, want 1", got)
	}
	for url, want := range map[string]string{"/assets/main.css": "body {}", "/": "<html></html>"} {
		if got := decodedBody(t, compressionRequest(h, "GET", url, "gzip", nil)); got != want {
			t.Fatalf("%s: got %q", url, got)
		}
	}
	for _, tc := range []struct {
		method, url, accept string
		headers             http.Header
		code                int
		body                string
	}{
		{"GET", "/assets/app.js", "br", nil, 200, source},
		{"GET", "/assets/app.js", "*, gzip;q=0", nil, 200, source},
		{"HEAD", "/assets/app.js", "gzip", nil, 200, ""},
		{"GET", "/assets/app.js", "gzip", http.Header{"Range": {"bytes=0-2"}}, 206, "con"},
		{"GET", "/assets/app.js", "gzip", http.Header{"If-Modified-Since": {modTime.UTC().Format(http.TimeFormat)}}, 304, ""},
		{"GET", "/assets/app.js", "gzip", http.Header{"If-Match": {`"missing"`}}, 412, ""},
		{"GET", "/assets/font.woff2", "gzip", nil, 200, "font"},
		{"GET", "/mark.svg", "gzip", nil, 200, "<svg/>"},
		{"GET", "/index.html", "gzip", nil, 301, ""},
		{"GET", "/assets/missing.js", "gzip", nil, 404, "404 page not found\n"},
	} {
		w := compressionRequest(h, tc.method, tc.url, tc.accept, tc.headers)
		if w.Code != tc.code || w.Header().Get("Content-Encoding") != "" || w.Body.String() != tc.body {
			t.Errorf("%s %s: status=%d headers=%v body=%q", tc.method, tc.url, w.Code, w.Header(), w.Body)
		}
	}
}

func TestJSONCompression(t *testing.T) {
	const payload = `{"ok":true}`
	for _, tc := range []struct {
		name, method, accept, contentType string
		status                            int
		headers                           http.Header
		compressed                        bool
	}{
		{"JSON with parameters", "GET", "gzip", "application/json; charset=utf-8", 200, nil, true},
		{"JSON error", "POST", "*;q=0.5", "application/json", 409, nil, true},
		{"no gzip", "GET", "br", "application/json", 200, nil, false},
		{"gzip refused", "GET", "gzip;q=0, *", "application/json", 200, nil, false},
		{"head", "HEAD", "gzip", "application/json", 200, nil, false},
		{"range", "GET", "gzip", "application/json", 200, http.Header{"Range": {"bytes=3-"}}, false},
		{"no content", "DELETE", "gzip", "application/json", 204, nil, false},
		{"not modified", "GET", "gzip", "application/json", 304, nil, false},
		{"image", "GET", "gzip", "image/svg+xml", 200, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hasBody := tc.method != "HEAD" && tc.status != 204 && tc.status != 304
			h := requestMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("Vary", "Cookie")
				if hasBody {
					w.Header().Set("Content-Length", "11")
				}
				w.WriteHeader(tc.status)
				if hasBody {
					_, _ = io.WriteString(w, payload)
				}
			}))
			w := compressionRequest(h, tc.method, "/api/v1/test", tc.accept, tc.headers)
			if w.Code != tc.status || w.Header().Get("Vary") != "Cookie" {
				t.Fatalf("status=%d headers=%v", w.Code, w.Header())
			}
			if tc.compressed {
				if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Accept-Encoding") ||
					w.Header().Get("Content-Length") != "" || decodedBody(t, w) != payload {
					t.Fatal("incorrect compressed JSON")
				}
			} else if w.Header().Get("Content-Encoding") != "" || (hasBody && w.Body.String() != payload) || (!hasBody && w.Body.Len() > 0) {
				t.Fatal("passthrough response changed")
			}
		})
	}
}
