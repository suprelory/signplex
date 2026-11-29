package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"signplex/internal/notification"
)

func TestNotificationManagementAuthenticationRedactionAndRevision(t *testing.T) {
	runner := testRunner(t)
	handler := New(runner, "")
	request := func(h http.Handler, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/v1"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	secure := New(runner, "admin-token")
	request(secure, "GET", "/notification-channels", "", 401)
	request(secure, "GET", "/notification-deliveries", "", 401)
	request(secure, "POST", "/notification-channels/unknown/test", "", 401)
	request(handler, "POST", "/notification-channels", `{"kind":"webhook","name":"bad","destination":{"url":"http://receiver.invalid"}}`, 400)
	for _, url := range []string{"https://evil.invalid/hook", "https://oapi.dingtalk.com.evil.invalid/robot/send?access_token=test", "https://oapi.dingtalk.com/robot/send?access_token=test&next=evil"} {
		body, _ := json.Marshal(map[string]any{"kind": "dingtalk", "name": "bad", "destination": map[string]string{"url": url}})
		request(handler, "POST", "/notification-channels", string(body), 400)
	}
	response := request(handler, "POST", "/notification-channels", `{"kind":"telegram","name":"运维","destination":{"bot_token":"12345:private_token","chat_id":"-100987654321"}}`, 201)
	var channel notification.Channel
	if err := json.Unmarshal(response.Body.Bytes(), &channel); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{response.Body.String(), request(handler, "GET", "/notification-channels", "", 200).Body.String()} {
		if strings.Contains(body, "private_token") || strings.Contains(body, "-100987654321") {
			t.Fatal("secret exposed")
		}
	}
	path := "/notification-channels/" + channel.ID
	request(handler, "PATCH", path, `{"enabled":true}`, 409)
	request(handler, "PATCH", path, `{"revision":1,"enabled":true}`, 200)
	request(handler, "PATCH", path, `{"revision":1,"enabled":false}`, 409)
	response = request(handler, "POST", path+"/test", "", 202)
	var queued struct {
		ID string `json:"delivery_id"`
	}
	json.Unmarshal(response.Body.Bytes(), &queued)
	if queued.ID == "" {
		t.Fatal("missing delivery id")
	}
	request(handler, "GET", "/notification-deliveries?limit=10&channel_id="+channel.ID, "", 200)
	request(handler, "GET", "/notification-deliveries/"+queued.ID, "", 200)
	request(handler, "POST", "/notification-deliveries/"+queued.ID+"/retry", "", 409)
	request(handler, "GET", "/notification-deliveries?limit=0", "", 400)
	request(handler, "GET", "/notification-deliveries?state=invalid", "", 400)
	request(handler, "DELETE", path, "", 400)
	request(handler, "DELETE", path+"?revision=1", "", 409)
	request(handler, "DELETE", path+"?revision="+strconv.Itoa(channel.Revision+1), "", 204)
	response = request(handler, "GET", "/notification-deliveries/"+queued.ID, "", 200)
	var delivery notification.Delivery
	json.Unmarshal(response.Body.Bytes(), &delivery)
	if delivery.State != "canceled" {
		t.Fatal(delivery)
	}
	request(handler, "POST", path+"/test", "", 404)
}
