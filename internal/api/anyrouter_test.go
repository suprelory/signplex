package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"signplex/internal/anyrouter"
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
	for _, body := range []string{`{"name":"one","access_token":"Bearer "}`, `{"name":"one","cookie":"opaque"}`, `{"name":"one","cookie":"session=a\r\nHeader: x"}`, `{"name":"one","cookie":"s=x","auth_token":"test-secret-test"}`, `{"name":"one","cookie":"s=x","access_token":"test-secret-token"}`} {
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
	var b service.AccountBalance
	call("GET", one+"/balance", "", 200, &b)
	if b.USD != nil || posts.Load() != 0 {
		t.Fatal(b)
	}
	var batch checkin.Batch
	call("POST", one+"/runs", "", 200, &batch)
	if batch.Completed != 1 || batch.Accounts[0].RewardValue != nil || posts.Load() != 1 {
		t.Fatal(batch)
	}
	call("GET", one+"/balance", "", 200, &b)
	if b.USD == nil || *b.USD != "1.500000" || b.RateSource != "anyrouter_default" {
		t.Fatal(b)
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

func TestAnyRouterAccessTokenThroughWebAPI(t *testing.T) {
	const token = "test-secret-access=="
	var cookieMode atomic.Bool
	var rejected atomic.Bool
	var posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("account credentials reached the public quota endpoint")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
			return
		}
		if cookieMode.Load() {
			if r.Header.Get("Cookie") != "session=test-secret-cookie" || r.Header.Get("Authorization") != "" {
				t.Error("credential replacement mixed the two modes")
			}
		} else {
			if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
				t.Error("bearer did not remain the only authentication method")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test-secret-unrelated", Path: "/"})
		}
		switch r.URL.Path {
		case anyrouter.ProfilePath:
			if rejected.Load() {
				fmt.Fprint(w, `{"success":false,"message_key":"auth.access_token_invalid"}`)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":71,"quota":750000}}`)
		case "/state":
			fmt.Fprintf(w, `{"success":true,"checked":%t}`, posts.Load() != 0)
		case anyrouter.CheckinPath:
			body, _ := io.ReadAll(r.Body)
			if r.Method != http.MethodPost || len(body) != 0 || r.Header.Get("New-API-User") != "71" {
				t.Error("invalid bearer check-in")
			}
			posts.Add(1)
			fmt.Fprintf(w, `{"success":true,"data":{"reward":%q}}`, token)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"bearer","kind":"anyrouter","base_url":%q,"timezone":"UTC","default_cron":"0 8 * * *","allow_http":true,"anyrouter":{"status_path":"/state","status_rule":{"field":"checked"}}}`, upstream.URL), 201, &site)
	accounts := "/sites/" + site.ID + "/accounts"
	call("POST", accounts, `{"name":"mixed","access_token":"sample-access","token":"sample-alias"}`, 400, nil)
	var a service.Account
	call("POST", accounts, fmt.Sprintf(`{"name":"one","access_token":%q}`, token), 201, &a)
	if a.AnyRouterAuth != anyrouter.BearerAuth {
		t.Fatal("created account did not identify its credential type")
	}
	call("POST", accounts, fmt.Sprintf(`{"name":"duplicate","token":%q}`, "Bearer "+token), 409, nil)
	path := accounts + "/" + a.ID
	var test checkin.AccountTest
	call("POST", path+"/test", "", 200, &test)
	if test.Status != "ready" || test.VerifiedUserID != 71 {
		t.Fatal(test)
	}
	var balance service.AccountBalance
	call("GET", path+"/balance", "", 200, &balance)
	if balance.USD != nil || posts.Load() != 0 {
		t.Fatal("testing the account populated its balance")
	}
	var batch checkin.Batch
	call("POST", path+"/runs", "", 200, &batch)
	if batch.NewlySigned != 1 || len(batch.Accounts) != 1 || batch.Accounts[0].RewardValue != nil {
		t.Fatal("unexpected bearer check-in result")
	}
	call("GET", path+"/balance", "", 200, &balance)
	if balance.USD == nil || *balance.USD != "1.500000" {
		t.Fatal(balance)
	}
	call("POST", path+"/runs", "", 200, nil)
	if posts.Load() != 1 {
		t.Fatal("duplicate submission")
	}
	stored, err := service.AccountByID(t.Context(), runner.DB, a.ID)
	if err != nil || bytes.Contains(stored.Box, []byte(token)) {
		t.Fatal("token storage error", err)
	}
	if _, err = runner.Vault.Token("cookie/"+site.ID, a.ID, stored.Box); err == nil {
		t.Fatal("cookie encryption purpose could read bearer")
	}
	call("PUT", path+"/credential", `{"access_token":"session=test-secret-cookie"}`, 200, nil)
	cookieMode.Store(true)
	var accountsAfter []service.Account
	call("GET", accounts, "", 200, &accountsAfter)
	if len(accountsAfter) != 1 || accountsAfter[0].Version != 2 || accountsAfter[0].AnyRouterAuth != anyrouter.CookieAuth || accountsAfter[0].VerifiedUserID != 71 {
		t.Fatal("replacement lost account binding or type")
	}
	call("POST", path+"/test", "", 200, &test)
	if test.Status != "already_signed" {
		t.Fatal(test)
	}
	call("PUT", path+"/credential", fmt.Sprintf(`{"access_token":%q}`, "Bearer "+token), 200, nil)
	cookieMode.Store(false)
	call("POST", path+"/test", "", 200, &test)
	if test.Status != "already_signed" || test.VerifiedUserID != 71 {
		t.Fatal(test)
	}
	rejected.Store(true)
	call("POST", path+"/test", "", 200, &test)
	if test.Status != "auth_invalid" || test.HTTP != http.StatusOK || test.Endpoint != anyrouter.ProfilePath {
		t.Fatal(test)
	}
	call("GET", accounts, "", 200, &accountsAfter)
	if len(accountsAfter) != 1 || !accountsAfter[0].NeedsCredentials || posts.Load() != 1 {
		t.Fatal("invalidated bearer did not request replacement")
	}
	call("GET", "/overview", "", 200, nil)
}
