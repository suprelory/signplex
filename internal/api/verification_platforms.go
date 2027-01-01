package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"signplex/internal/service"
	"signplex/internal/verification"
)

// A file may contain untrusted data. Validate it before opening the editor,
// without accepting credentials or making any outbound request.
func (s server) previewVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	var template struct {
		Name    string              `json:"name"`
		BaseURL string              `json:"base_url"`
		Config  verification.Config `json:"config"`
	}
	if !decode(w, r, &template) {
		return
	}
	if template.BaseURL != "" {
		var ok bool
		template.BaseURL, ok = verification.ParseBaseURL(template.BaseURL)
		if !ok {
			fail(w, 400, "导入的 API 地址无效")
			return
		}
	}
	if err := template.Config.Validate(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	jsonResponse(w, 200, template)
}

func (s server) verificationPlatforms(w http.ResponseWriter, r *http.Request) {
	platforms, err := s.runner.VerificationPlatforms(r.Context())
	s.result(w, r, http.StatusOK, platforms, err)
}

func (s server) updateVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	var input service.PlatformInput
	if !decode(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "provider")
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	p, err := s.runner.SaveVerificationPlatform(r.Context(), id, input)
	s.result(w, r, status, p, err)
}

func platformRevision(w http.ResponseWriter, r *http.Request) (int64, bool) {
	var input struct {
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &input) {
		return 0, false
	}
	if input.Revision < 1 {
		fail(w, http.StatusBadRequest, "请提供当前平台版本")
		return 0, false
	}
	return input.Revision, true
}

func (s server) deleteVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	revision, ok := platformRevision(w, r)
	if !ok {
		return
	}
	err := s.runner.DeleteVerificationPlatform(r.Context(), chi.URLParam(r, "provider"), revision)
	s.result(w, r, http.StatusOK, struct{}{}, err)
}

func (s server) moveVerificationPlatform(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Target string `json:"target"`
	}
	if !decode(w, r, &input) {
		return
	}
	err := s.runner.MoveVerificationPlatform(r.Context(), chi.URLParam(r, "provider"), input.Target)
	s.result(w, r, http.StatusOK, struct{}{}, err)
}

func (s server) clearVerificationKey(w http.ResponseWriter, r *http.Request) {
	revision, ok := platformRevision(w, r)
	if !ok {
		return
	}
	p, err := s.runner.ClearVerificationKey(r.Context(), chi.URLParam(r, "provider"), revision)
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
