package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"signplex/internal/historycleanup"
)

func TestHistoryCleanupAPI(t *testing.T) {
	f := newDeletionFixture(t)
	h := New(f.Runner, "")
	request := func(handler http.Handler, method, path, body, origin string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/v1"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:4321"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: HTTP %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	const settings = "/settings/history-cleanup"
	const preview = "/runs/cleanup/preview"
	const start = "/runs/cleanup"
	secure := New(f.Runner, "secret-admin")
	for _, entry := range []struct{ method, path, body string }{{"GET", settings, ""}, {"PUT", settings, `{"enabled":true,"retention_days":30,"revision":1}`}, {"POST", preview, `{"older_than_days":30}`}, {"POST", start, `{"preview_id":"missing"}`}, {"GET", start + "/missing", ""}} {
		request(secure, entry.method, entry.path, entry.body, "", 401)
		if entry.method != "GET" {
			request(h, entry.method, entry.path, entry.body, "https://other.invalid", 403)
		}
	}
	var config historycleanup.Settings
	response := request(h, "GET", settings, "", "", 200)
	if err := json.Unmarshal(response.Body.Bytes(), &config); err != nil || config.Enabled || config.RetentionDays != 30 {
		t.Fatal(config, err)
	}
	for _, body := range []string{`{}`, `{"enabled":true,"retention_days":0,"revision":1}`, `{"enabled":true,"retention_days":1.5,"revision":1}`, `{"enabled":true,"retention_days":30,"unknown":true}`} {
		request(h, "PUT", settings, body, "", 400)
	}
	request(h, "PUT", settings, `{"enabled":true,"retention_days":30,"revision":1}`, "", 200)
	request(h, "PUT", settings, `{"enabled":false,"retention_days":30,"revision":1}`, "", 409)
	request(h, "PUT", settings, `{"enabled":false,"retention_days":30,"revision":2}`, "", 200)
	request(h, "POST", preview, `{}`, "", 400)
	request(h, "POST", preview, `{"older_than_days":30,"site_id":"`+f.other.ID+`","account_id":"`+f.account.ID+`"}`, "", 404)
	request(h, "POST", start, `{}`, "", 400)
	request(h, "GET", start+"/missing", "", "", 404)
	f.exec(t, `INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,'2026-10-01','UTC','manual','signed',1,2)`, f.account.ID)
	response = request(h, "POST", preview, `{"older_than_days":30}`, "", 200)
	var job historycleanup.Job
	if err := json.Unmarshal(response.Body.Bytes(), &job); err != nil || job.Eligible != 1 || job.State != "preview" {
		t.Fatal(job, err)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM runs") // preview never deletes
	request(h, "POST", start, `{"preview_id":"`+job.ID+`"}`, "", 202)
	request(h, "POST", start, `{"preview_id":"`+job.ID+`"}`, "", 202)
	if err := (historycleanup.Manager{Config: f.Config}).Process(t.Context()); err != nil {
		t.Fatal(err)
	}
	response = request(h, "GET", start+"/"+job.ID, "", "", 200)
	if err := json.Unmarshal(response.Body.Bytes(), &job); err != nil || job.State != "succeeded" || job.Deleted != 1 {
		t.Fatal(job, err)
	}
	if strings.Contains(response.Body.String(), "lease_owner") || strings.Contains(response.Body.String(), "token_box") {
		t.Fatal("internal data exposed")
	}
	f.count(t, 3, "SELECT COUNT(*) FROM accounts")
	request(h, "GET", "/runs?limit=10", "", "", 200)

	// Automatic cleanup reports deliveries separately from sign-ins. Removing a
	// run must not remove a recent delivery that references it.
	f.exec(t, `INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,'2026-10-02','UTC','manual','signed',1,2)`, f.account.ID)
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at) VALUES('channel','webhook','test',1,'{}','test',1)`)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,run_id,payload,state,next_attempt_at,created_at,finished_at) VALUES
		('old','channel',1,'old','run.alert',(SELECT id FROM runs),'{}','sent',1,1,2),
		('recent','channel',1,'recent','run.recovered',(SELECT id FROM runs),'{}','sent',1,1,?),
		('test','channel',1,'test','channel.test',NULL,'{}','canceled',1,1,NULL)`, f.Now().Unix())
	request(h, "PUT", settings, `{"enabled":true,"retention_days":30,"revision":3}`, "", 200)
	if err := (historycleanup.Manager{Config: f.Config}).Process(t.Context()); err != nil {
		t.Fatal(err)
	}
	response = request(h, "GET", settings, "", "", 200)
	if err := json.Unmarshal(response.Body.Bytes(), &config); err != nil || config.Last == nil || config.Last.Deleted != 1 || config.Last.DeliveriesDeleted != 2 {
		t.Fatal(config.Last, err)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM notification_deliveries WHERE id='recent' AND run_id IS NULL AND history_deleted_at IS NULL AND payload IS NOT NULL")
	f.checkForeignKeys(t)
}
