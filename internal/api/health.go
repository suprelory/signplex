package api

import (
	"context"
	"io"
	"net/http"
	"time"
)

func health(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, "ok\n")
}

func (s server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancel()

	// Read the singleton row so an empty or uninitialized database cannot pass.
	var id int
	if err := s.runner.Reader().QueryRowContext(ctx, "SELECT id FROM settings WHERE id=1").Scan(&id); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	health(w, r)
}
