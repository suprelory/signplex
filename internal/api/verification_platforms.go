package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func (s server) verificationPlatforms(w http.ResponseWriter, r *http.Request) {
	platforms, err := s.runner.VerificationPlatforms(r.Context())
	s.result(w, r, http.StatusOK, platforms, err)
}

func (s server) updateVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool   `json:"enabled"`
		BaseURL *string `json:"base_url"`
		APIKey  *string `json:"api_key"`
	}
	if !decode(w, r, &input) {
		return
	}
	p, err := s.runner.UpdateVerificationPlatform(r.Context(), chi.URLParam(r, "provider"), input.Enabled, input.BaseURL, input.APIKey)
	s.result(w, r, http.StatusOK, p, err)
}

func (s server) clearVerificationKey(w http.ResponseWriter, r *http.Request) {
	p, err := s.runner.ClearVerificationKey(r.Context(), chi.URLParam(r, "provider"))
	s.result(w, r, http.StatusOK, p, err)
}

func (s server) refreshVerificationBalance(w http.ResponseWriter, r *http.Request) {
	p, err := s.requestRunner(w).RefreshVerificationBalance(r.Context(), chi.URLParam(r, "provider"), nil)
	s.result(w, r, http.StatusOK, p, err)
}

func (s server) testVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	p, err := s.requestRunner(w).TestVerificationPlatform(r.Context(), chi.URLParam(r, "provider"), nil)
	s.result(w, r, http.StatusOK, p, err)
}
