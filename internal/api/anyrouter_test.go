package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"signplex/internal/checkin"
	"signplex/internal/service"
)

func TestAnyRouterWebCredentialsAndAnonymousRate(t *testing.T) {
	var posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/api/status":
			if r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" {
				t.Error("credentials in public rate lookup")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":0}}`)
		case "/app/api/user/self":
			if c, err := r.Cookie("session"); err != nil || c.Value != "test-secret-import" && c.Value != "test-secret-rotated" {
				t.Error("wrong Cookie")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test-secret-rotated", Path: "/app"})
			fmt.Fprint(w, `{"success":true,"data":{"id":9007199254740993,"quota":750000,"private":"test-secret-extra"}}`)
		case "/app/api/user/sign_in":
			posts.Add(1)
			fmt.Fprint(w, `{"ret":1,"data":{"reward":"session=test-secret-rotated"},"message":"test-secret-response"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"router","kind":"anyrouter","base_url":%q,"timezone":"UTC","default_cron":"0 8 * * *","allow_http":true}`, upstream.URL+"/app"), 201, &site)
	if site.AnyRouter == nil || site.AnyRouter.RewardField != "data.reward" || site.ConfigRevision != 1 {
		t.Fatal(site)
	}
	base := "/sites/" + site.ID
	for _, cfg := range []string{`{"status_path":"//external","status_rule":{"field":"data.ok"}}`, `{"status_path":"/state"}`, `{"reward_field":"/data/reward"}`, `{"status_path":"/s","status_rule":{"field":"data.ok","signed_value":1,"unsigned_value":1.0}}`} {
		call("PATCH", base, `{"anyrouter":`+cfg+"}", 400, nil)
	}
	call("PATCH", base, `{"anyrouter":{"status_path":"/s","status_rule":{"field":"items.0.checked"},"status_success":{"field":""}}}`, 200, &site)
	if site.AnyRouter.StatusSuccess == nil || site.AnyRouter.StatusSuccess.Field != "" {
		t.Fatal("explicit empty condition lost")
	}
	call("PATCH", base, `{"anyrouter":{}}`, 200, nil)
	accounts := base + "/accounts"
	for _, body := range []string{`{"name":"one","token":"test-secret-token"}`, `{"name":"one","cookie":"opaque"}`, `{"name":"one","cookie":"session=a\r\nHeader: x"}`, `{"name":"one","cookie":"s=x","auth_token":"test-secret-test"}`} {
		call("POST", accounts, body, 400, nil)
	}
	var a service.Account
	call("POST", accounts, `{"name":"one","cookie":"Cookie: session=test-secret-import; opt=dark"}`, 201, &a)
	call("POST", accounts, `{"name":"duplicate","cookie":"opt=dark; session=test-secret-import"}`, 409, nil)
	one := accounts + "/" + a.ID
	call("PATCH", base, `{"kind":"new-api"}`, 409, nil)
	var test checkin.AccountTest
	call("POST", one+"/test", "", 200, &test)
	if !test.SessionValid || test.Status != "session_valid" || test.HasStatusQuery == nil || *test.HasStatusQuery || test.VerifiedUserID != 9007199254740993 {
		t.Fatal(test)
	}
	var b accountBalance
	call("GET", one+"/balance", "", 200, &b)
	if b.USD == nil || *b.USD != "1.500000" || b.RateSource != "anyrouter_default" || posts.Load() != 0 {
		t.Fatal(b)
	}
	var batch checkin.Batch
	call("POST", one+"/runs", "", 200, &batch)
	if batch.Completed != 1 || batch.Accounts[0].RewardValue != nil || posts.Load() != 1 {
		t.Fatal(batch)
	}
	call("GET", fmt.Sprintf("/runs/%d", batch.Accounts[0].ID), "", 200, nil)
	call("GET", "/overview", "", 200, nil)
	call("PUT", one+"/credential", `{"refresh_token":"test-secret-other","cookie":"a=b"}`, 400, nil)
	call("PUT", one+"/credential", `{"cookie":"session=test-secret-manual"}`, 200, nil)
	var list []service.Account
	call("GET", accounts, "", 200, &list)
	if len(list) != 1 || list[0].Version != 2 || list[0].CookieStatus != "unverified" || list[0].VerifiedUserID != test.VerifiedUserID {
		t.Fatal(list)
	}
}
