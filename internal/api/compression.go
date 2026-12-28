package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

func acceptsGzip(r *http.Request) bool {
	if r.Method == http.MethodHead || r.Header.Get("Range") != "" {
		return false
	}
	wildcard := false
	for _, line := range r.Header.Values("Accept-Encoding") {
		for item := range strings.SplitSeq(line, ",") {
			coding, params, err := mime.ParseMediaType(item)
			if err != nil || (coding != "gzip" && coding != "*") {
				continue
			}
			allowed := true
			if q, ok := params["q"]; ok {
				weight, err := strconv.ParseFloat(q, 64)
				allowed = err == nil && weight > 0 && weight <= 1
			}
			if coding == "gzip" {
				return allowed
			}
			wildcard = allowed
		}
	}
	return wildcard
}

var jsonWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

type jsonGzipWriter struct {
	http.ResponseWriter
	api     bool
	accepts bool
	status  int
	gzip    *gzip.Writer
}

func (w *jsonGzipWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *jsonGzipWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	if status < 100 || status > 999 {
		panic("invalid HTTP status")
	}
	if status < 200 && status != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if !w.api || status == http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(status)
		w.status = status
		return
	}
	h := w.Header()
	mediaType, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if mediaType == "application/json" && status != http.StatusNoContent && status != http.StatusNotModified && h.Get("Content-Encoding") == "" {
		h.Add("Vary", "Accept-Encoding")
		if w.accepts {
			h.Del("Content-Length")
			h.Set("Content-Encoding", "gzip")
			w.gzip = jsonWriters.Get().(*gzip.Writer)
			w.gzip.Reset(w.ResponseWriter)
		}
	}
	w.ResponseWriter.WriteHeader(status)
	w.status = status
}

func (w *jsonGzipWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip != nil {
		return w.gzip.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// A controller flush commits the status even without a call to Write.
func (w *jsonGzipWriter) FlushError() error {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip != nil {
		if err := w.gzip.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *jsonGzipWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *jsonGzipWriter) close() {
	if w.gzip != nil {
		_ = w.gzip.Close()
		w.gzip.Reset(io.Discard)
		jsonWriters.Put(w.gzip)
	}
}

type gzipAssetWriter struct{ http.ResponseWriter }

func (w gzipAssetWriter) WriteHeader(status int) {
	// ServeContent also handles conditional requests. Only a 200 carries gzip bytes.
	if status == http.StatusOK {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.ResponseWriter.WriteHeader(status)
}

func compressedFiles(files fs.FS) http.Handler {
	plain := http.FileServerFS(files)
	var cache sync.Map
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		switch path.Ext(name) {
		case ".js", ".mjs", ".css", ".html", ".json", ".txt":
			w.Header().Add("Vary", "Accept-Encoding")
		default:
			plain.ServeHTTP(w, r)
			return
		}
		if !acceptsGzip(r) || !fs.ValidPath(name) || strings.HasSuffix(r.URL.Path, "/index.html") {
			plain.ServeHTTP(w, r)
			return
		}
		info, err := fs.Stat(files, name)
		if err != nil || !info.Mode().IsRegular() {
			plain.ServeHTTP(w, r)
			return
		}
		// Only canonical names of existing embedded files can enter the cache.
		load, _ := cache.LoadOrStore(name, sync.OnceValues(func() ([]byte, error) {
			data, err := fs.ReadFile(files, name)
			if err != nil {
				return nil, err
			}
			var buf bytes.Buffer
			writer := gzip.NewWriter(&buf)
			_, _ = writer.Write(data)
			_ = writer.Close()
			return buf.Bytes(), nil
		}))
		data, err := load.(func() ([]byte, error))()
		if err != nil {
			plain.ServeHTTP(w, r)
			return
		}
		http.ServeContent(gzipAssetWriter{w}, r, name, info.ModTime(), bytes.NewReader(data))
	})
}
