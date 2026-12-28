package api

import "net/http"

type schedulePreview struct {
	NextAt             int64 `json:"next_at"`
	RandomDelayMinutes int   `json:"random_delay_minutes"`
}

func (s server) previewSchedule(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Cron               string `json:"cron"`
		Timezone           string `json:"timezone"`
		RandomDelayMinutes int    `json:"random_delay_minutes"`
	}
	if !decode(w, r, &input) {
		return
	}
	base, err := s.runner.PreviewSchedule(input.Cron, input.Timezone, input.RandomDelayMinutes)
	s.result(w, r, http.StatusOK, schedulePreview{NextAt: base, RandomDelayMinutes: input.RandomDelayMinutes}, err)
}
