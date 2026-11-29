package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"signplex/internal/historycleanup"
)

func (s server) cleanup() historycleanup.Manager {
	return historycleanup.Manager{Config: s.runner.Config}
}

func (s server) historyCleanupSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.cleanup().Settings(r.Context())
	s.result(w, r, http.StatusOK, v, err)
}

func (s server) saveHistoryCleanupSettings(w http.ResponseWriter, r *http.Request) {
	var input historycleanup.SettingsInput
	if !decode(w, r, &input) {
		return
	}
	v, err := s.cleanup().SaveSettings(r.Context(), input)
	s.result(w, r, http.StatusOK, v, err)
}

func (s server) previewHistoryCleanup(w http.ResponseWriter, r *http.Request) {
	var input historycleanup.Scope
	if !decode(w, r, &input) {
		return
	}
	v, err := s.cleanup().Preview(r.Context(), input)
	s.result(w, r, http.StatusOK, v, err)
}

func (s server) startHistoryCleanup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		PreviewID string `json:"preview_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.PreviewID == "" {
		fail(w, http.StatusBadRequest, "请先预览清理范围")
		return
	}
	v, err := s.cleanup().Start(r.Context(), input.PreviewID)
	s.result(w, r, http.StatusAccepted, v, err)
}

func (s server) historyCleanupJob(w http.ResponseWriter, r *http.Request) {
	v, err := s.cleanup().Job(r.Context(), chi.URLParam(r, "job"))
	s.result(w, r, http.StatusOK, v, err)
}
