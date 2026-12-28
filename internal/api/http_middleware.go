package api

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"signplex/internal/secret"
)

func requestRoute(r *http.Request) string {
	if ctx := chi.RouteContext(r.Context()); ctx != nil {
		if pattern := ctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	// No path fallback: the URL can contain account IDs or query credentials.
	return "unmatched"
}

func requestHeaders(h http.Header, id string) {
	h.Set("X-Request-ID", id)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

func internalFailure(w http.ResponseWriter) {
	fail(w, http.StatusInternalServerError, "操作未能完成，请在服务日志中查看请求 ID "+w.Header().Get("X-Request-ID"))
}

func requestMiddleware(logger, accessLog *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := secret.ID()
			requestHeaders(w.Header(), id)
			api := r.URL.Path == "/api/v1" || strings.HasPrefix(r.URL.Path, "/api/v1/")
			out := &jsonGzipWriter{ResponseWriter: w, api: api, accepts: api && acceptsGzip(r)}
			if accessLog != nil {
				start := time.Now()
				defer func() {
					accessLog.InfoContext(r.Context(), "http request",
						"request_id", id, "method", requestMethod(r), "route", requestRoute(r),
						"http_status", out.statusCode(), "duration_ms", float64(time.Since(start))/float64(time.Millisecond))
				}()
			}
			// On panic the original compressor must stay open until recovery
			// either writes an error or leaves the committed response alone.
			defer out.close()
			defer func() {
				failure := recover()
				if failure == nil {
					return
				}
				if failure == http.ErrAbortHandler {
					panic(failure)
				}
				committed := out.status != 0
				if !committed {
					// Drop partial response metadata, including cookies and length.
					clear(out.Header())
					requestHeaders(out.Header(), id)
					internalFailure(out)
				}
				if logger != nil {
					// Panic values and traces may contain request data.
					logger.ErrorContext(r.Context(), "http handler panic",
						"request_id", id, "method", requestMethod(r), "route", requestRoute(r),
						"http_status", out.statusCode(), "committed", committed)
				}
			}()
			next.ServeHTTP(out, r)
		})
	}
}

// Unknown method tokens are user input, just like URL segments.
func requestMethod(r *http.Request) string {
	switch r.Method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "CONNECT", "TRACE":
		return r.Method
	}
	return "OTHER"
}
