package api

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"signplex/internal/notification"
)

func (s server) notifications() notification.Manager {
	return notification.Manager{Config: s.runner.Config}
}
func (s server) notificationChannels(w http.ResponseWriter, r *http.Request) {
	v, e := s.notifications().Channels(r.Context())
	s.result(w, r, 200, v, e)
}
func (s server) saveNotificationChannel(w http.ResponseWriter, r *http.Request) {
	var input notification.ChannelInput
	if !decode(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "channel")
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	v, e := s.notifications().SaveChannel(r.Context(), id, input)
	s.result(w, r, status, v, e)
}
func (s server) deleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	revision, e := strconv.Atoi(r.URL.Query().Get("revision"))
	if e != nil || revision < 1 {
		fail(w, 400, "请提供渠道版本 revision")
		return
	}
	if e = s.notifications().DeleteChannel(r.Context(), chi.URLParam(r, "channel"), revision); e != nil {
		s.result(w, r, 204, nil, e)
		return
	}
	w.WriteHeader(204)
}
func (s server) testNotificationChannel(w http.ResponseWriter, r *http.Request) {
	id, e := s.notifications().TestChannel(r.Context(), chi.URLParam(r, "channel"))
	s.result(w, r, 202, map[string]string{"delivery_id": id}, e)
}
func (s server) notificationDeliveries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := notification.DeliveryFilter{ChannelID: q.Get("channel_id"), BatchID: q.Get("batch_id"), State: q.Get("state"), Limit: 20}
	var err error
	if raw := q.Get("limit"); raw != "" {
		f.Limit, err = strconv.Atoi(raw)
		if err != nil {
			fail(w, 400, "分页无效")
			return
		}
	}
	if raw := q.Get("offset"); raw != "" {
		f.Offset, err = strconv.Atoi(raw)
		if err != nil {
			fail(w, 400, "分页无效")
			return
		}
	}
	if raw := q.Get("run_id"); raw != "" {
		f.RunID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || f.RunID < 1 {
			fail(w, 400, "任务编号无效")
			return
		}
	}
	v, e := s.notifications().Deliveries(r.Context(), f)
	s.result(w, r, 200, v, e)
}
func (s server) notificationDelivery(w http.ResponseWriter, r *http.Request) {
	v, e := s.notifications().Delivery(r.Context(), chi.URLParam(r, "delivery"))
	s.result(w, r, 200, v, e)
}
func (s server) deleteNotificationDelivery(w http.ResponseWriter, r *http.Request) {
	e := s.notifications().DeleteDelivery(r.Context(), chi.URLParam(r, "delivery"))
	if e != nil {
		s.result(w, r, http.StatusNoContent, nil, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s server) deleteNotificationDeliveries(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.notifications().DeleteDeliveries(r.Context(), input.IDs); err != nil {
		s.result(w, r, http.StatusNoContent, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s server) retryNotificationDelivery(w http.ResponseWriter, r *http.Request) {
	e := s.notifications().Retry(r.Context(), chi.URLParam(r, "delivery"))
	s.result(w, r, 202, map[string]string{"delivery_id": chi.URLParam(r, "delivery")}, e)
}
