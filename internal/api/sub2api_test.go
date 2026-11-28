package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"signplex/internal/checkin"
	"signplex/internal/service"
)

func TestSub2APIWebConfigurationAndReadOnlyCredentials(t *testing.T) {
	const access = "test-secret-access"
	const refresh = "test-secret-refresh"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+access || r.Method != http.MethodGet {
			t.Error("unexpected upstream request")
		}
		switch r.URL.Path {
		case "/app/status":
			io.WriteString(w, `{"code":0,"data":{"checked":false,"private":"test-secret-response"}}`)
		case "/app/api/v1/auth/me":
			io.WriteString(w, `{"code":0,"data":{"id":1,"balance":-1.25,"private":"test-secret-response"}}`)
		default:
			t.Error("unexpected path")
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	runner := testRunner(t)
	h := New(runner, "")
	call := credentialRequest(t, h)
	body := fmt.Sprintf(`{"name":"fork","base_url":%q,"kind":"sub2api","timezone":"UTC","default_cron":"0 8 * * *","allow_http":true,"sub2api":{"status_path":"/status","submit_path":"/submit","status_rule":{"field":"data.checked","signed_value":true,"unsigned_value":false},"reward_field":"data.bonus"}}`, upstream.URL+"/app")
	var site service.Site
	call("POST", "/sites", strings.Replace(body, "data.checked", "/data/checked", 1), 400, nil)
	call("POST", "/sites", body, 201, &site)
	if site.Kind != "sub2api" || site.Sub2API == nil || site.Sub2API.RewardField != "data.bonus" || site.ConfigRevision != 1 {
		t.Fatal("lost site settings")
	}
	path := "/sites/" + site.ID + "/accounts"
	call("POST", path, `{"name":"one","token":"bad-field"}`, 400, nil)
	tokens := fmt.Sprintf(`{"name":"one","auth_token":%q,"refresh_token":%q,"token_expires_at":"4102444800000"}`, access, refresh)
	call("POST", path, strings.Replace(tokens, "4102444800000", "4102444800", 1), 400, nil)
	var a service.Account
	call("POST", path, tokens, 201, &a)
	if !a.HasRefresh || a.ExpiresAt == nil || *a.ExpiresAt != 4102444800000 {
		t.Fatal("lost session settings")
	}
	call("POST", path, fmt.Sprintf(`{"name":"two","auth_token":"different","refresh_token":%q}`, refresh), 409, nil)
	call("PATCH", "/sites/"+site.ID, `{"kind":"new-api"}`, 409, nil)
	call("PATCH", "/sites/"+site.ID, `{"sub2api":{"status_path":"/status","submit_path":"/other","status_rule":{"field":"data.checked"},"reward_field":"bonus.amount"}}`, 200, &site)
	if site.ConfigRevision != 2 || site.Sub2API.RewardField != "bonus.amount" {
		t.Fatal("configuration revision not advanced")
	}
	account := path + "/" + a.ID
	var test checkin.AccountTest
	call("POST", account+"/test", "", 200, &test)
	if test.Status != "ready" || test.HTTP != 200 || test.Field != "data.checked" || string(test.Value) != "false" {
		t.Fatal(test)
	}
	var balance service.AccountBalance
	call("GET", account+"/balance", "", 200, &balance)
	if balance.Quota != nil || balance.USD != nil || balance.At != nil {
		t.Fatal(balance)
	}
	call("GET", "/overview", "", 200, nil)
	call("PUT", account+"/credential", `{"auth_token":"new-access"}`, 200, nil)
	var list []service.Account
	call("GET", path, "", 200, &list)
	if len(list) != 1 || list[0].Version != 2 || list[0].HasRefresh || list[0].ExpiresAt != nil {
		t.Fatal("credential replacement retained old session")
	}
}

func credentialRequest(t *testing.T, h http.Handler) func(method, path, body string, want int, out any) {
	t.Helper()
	return func(method, path, body string, want int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/v1"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "test-secret-") {
			t.Fatal("management response disclosed credentials or raw response data")
		}
		if rec.Code != want {
			t.Fatalf("%s %s HTTP %d (%s)", method, path, rec.Code, rec.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
}
