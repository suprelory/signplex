package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func logEntry(t *testing.T, logs *bytes.Buffer) map[string]any {
	t.Helper()
	var entry map[string]any
	if bytes.Contains(logs.Bytes(), []byte("private-fixture")) {
		t.Fatal("log contains request data")
	}
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestHTTPPanicRecovery(t *testing.T) {
	for _, encoding := range []string{"identity", "gzip"} {
		for _, stage := range []string{"before", "header", "write", "flush"} {
			t.Run(encoding+"/"+stage, func(t *testing.T) {
				var failures, requests bytes.Buffer
				r := chi.NewRouter()
				r.Use(requestMiddleware(slog.New(slog.NewJSONHandler(&failures, nil)), slog.New(slog.NewJSONHandler(&requests, nil))))
				const pattern = "/api/v1/items/{item}"
				const original = `{"saved":true}`
				r.Post(pattern, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch stage {
					case "before":
						w.Header().Set("Content-Length", "1")
						w.Header().Set("Content-Encoding", "broken")
						w.Header().Set("Set-Cookie", "private-fixture-cookie")
						w.Header().Set("Cache-Control", "public")
					case "header":
						w.WriteHeader(http.StatusAccepted)
					case "write":
						_, _ = io.WriteString(w, original)
					case "flush":
						if err := http.NewResponseController(w).Flush(); err != nil {
							t.Error(err)
						}
					}
					panic("private-fixture-panic")
				})
				req := httptest.NewRequest("POST", "/api/v1/items/private-fixture-id?q=private-fixture-query", strings.NewReader("private-fixture-body"))
				req.Header.Set("X-Request-ID", "private-fixture-request-id")
				req.Header.Set("Accept-Encoding", encoding)
				req.Header.Set("Authorization", "Bearer private-fixture-bearer")
				req.Header.Set("Cookie", "session=private-fixture-session")
				reply := httptest.NewRecorder()
				r.ServeHTTP(reply, req)
				h := reply.Result().Header
				id := h.Get("X-Request-ID")
				if id == "" || strings.Contains(id, "private-fixture") || h.Get("Cache-Control") != "no-store" || h.Get("Set-Cookie") != "" || h.Get("Content-Length") != "" {
					t.Fatal("invalid recovery headers")
				}
				body := reply.Body.String()
				if encoding == "gzip" {
					body = decodedBody(t, reply)
				}
				want := 200
				switch stage {
				case "before":
					want = 500
					var data map[string]string
					if json.Unmarshal([]byte(body), &data) != nil || !strings.Contains(data["error"], id) || strings.Contains(body, "private-fixture") {
						t.Fatal("invalid error response")
					}
				case "write":
					if body != original {
						t.Fatal("committed JSON changed")
					}
				case "header", "flush":
					if stage == "header" {
						want = 202
					}
					if body != "" {
						t.Fatal("appended body after response commit")
					}
				}
				if reply.Code != want {
					t.Fatalf("got %d, want %d", reply.Code, want)
				}
				failure, access := logEntry(t, &failures), logEntry(t, &requests)
				for _, row := range []map[string]any{failure, access} {
					if row["request_id"] != id || row["http_status"] != float64(want) || row["method"] != "POST" || row["route"] != pattern {
						t.Fatal("missing correlation data", row)
					}
				}
				if failure["committed"] != (stage != "before") || failure["level"] != "ERROR" || access["duration_ms"] == nil || access["level"] != "INFO" {
					t.Fatal("incorrect error or access log")
				}
			})
		}
	}
}

func TestRequestHeadersAndAccessLog(t *testing.T) {
	var logs bytes.Buffer
	runner := testRunner(t)
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	runner.Logger = logger
	disabled := New(runner, "test-admin")
	req := httptest.NewRequest("GET", "http://localhost/api/v1/session", nil)
	disabled.ServeHTTP(httptest.NewRecorder(), req)
	if logs.Len() != 0 {
		t.Fatal("access logging must be opt-in")
	}
	opts := Options{AccessLog: logger}
	h := NewWithOptions(runner, "test-admin", opts)
	local := NewWithOptions(runner, "", opts)
	for _, tc := range []struct {
		handler              http.Handler
		method, path, origin string
		status               int
	}{
		{h, "GET", "/", "", 200},
		{h, "GET", "/api/v1/session", "", 200},
		{h, "GET", "/api/v1/overview", "", 401},
		{h, "GET", "/api/v1/private-fixture-missing", "", 404},
		{h, "POST", "/api/v1/session", "https://other.example", 403},
		{local, "GET", "/api/v1/session", "", 403},
		{h, "private-fixture-method", "/api/v1/session", "", 405},
	} {
		logs.Reset()
		req := httptest.NewRequest(tc.method, "http://panel.example"+tc.path+"?token=private-fixture-query", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		reply := httptest.NewRecorder()
		tc.handler.ServeHTTP(reply, req)
		header := reply.Result().Header
		id := header.Get("X-Request-ID")
		if id == "" || header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Referrer-Policy") != "no-referrer" || reply.Code != tc.status {
			t.Fatalf("%s %s: HTTP %d, id %s", tc.method, tc.path, reply.Code, id)
		}
		if tc.path != "/" && header.Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected cache policy")
		}
		row := logEntry(t, &logs)
		if row["http_status"] != float64(tc.status) || row["request_id"] != id || row["route"] == "" {
			t.Fatal(row)
		}
	}
}

func TestHTTPAbortIsPreserved(t *testing.T) {
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Fatal("net/http abort must propagate")
		}
	}()
	h := requestMiddleware(nil, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/session", nil))
}
