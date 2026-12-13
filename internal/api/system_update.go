package api

import "net/http"

func (s server) systemUpdate(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, s.updates.Get(r.Context()))
}

func (s server) checkSystemUpdate(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, s.updates.Check(r.Context()))
}
