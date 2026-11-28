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
		case "/app/login":
			if r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" {
				t.Error("authenticated protection request")
			}
			fmt.Fprint(w, "<html>Login</html>")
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
	call("POST", accounts, `{"name":"one","cookie":"Cookie: session=test-secret-import","remote_user_id":"9007199254740993"}`, 201, &a)
	call("POST", accounts, `{"name":"duplicate","cookie":"session=test-secret-import","remote_user_id":"9007199254740993"}`, 409, nil)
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

func TestAnyRouterLegacyTokenRequiresAtomicCookieReplacement(t *testing.T) {
	const token = "test-secret-access=="
	var calls, posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == anyrouter.ProtectionPath || r.URL.Path == "/api/status" {
			if r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" || r.Header.Get("Authorization") != "" {
				t.Error("credentials reached public endpoint")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
			return
		}
		if r.Header.Get("Cookie") != "session=test-secret-cookie" || r.Header.Get("Authorization") != "" || r.Header.Get("New-Api-User") != "71" {
			t.Error("incorrect cookie or user ID")
		}
		switch r.URL.Path {
		case anyrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":71,"quota":750000}}`)
		case anyrouter.SignInPath:
			body, _ := io.ReadAll(r.Body)
			if r.Method != http.MethodPost || string(body) != "{}" {
				t.Error("incorrect primary submission")
			}
			posts.Add(1)
			fmt.Fprint(w, `{"success":true,"message":"签到成功"}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"legacy","kind":"anyrouter","base_url":%q,"timezone":"UTC","default_cron":"0 8 * * *","allow_http":true}`, upstream.URL), 201, &site)
	accounts := "/sites/" + site.ID + "/accounts"
	for _, body := range []string{
		`{"name":"one","access_token":"test-secret-access","remote_user_id":"71"}`,
		`{"name":"one","token":"test-secret-access","remote_user_id":"71"}`,
		`{"name":"one","cookie":"session=test-secret-cookie"}`,
		`{"name":"one","cookie":"session=test-secret-cookie","remote_user_id":null}`,
		`{"name":"one","cookie":"session=test-secret-cookie","remote_user_id":0}`,
	} {
		call("POST", accounts, body, 400, nil)
	}
	var a service.Account
	call("POST", accounts, `{"name":"one","cookie":"session=test-secret-cookie","remote_user_id":"71"}`, 201, &a)
	// Emulate a pre-upgrade Bearer account without changing its credential version.
	box := runner.Vault.Seal("anyrouter/bearer/"+site.ID, a.ID, token)
	if _, err := runner.DB.Exec("UPDATE accounts SET token_box=?,remote_user_id=NULL WHERE id=?", box, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.DB.Exec("UPDATE anyrouter_sessions SET auth_mode='bearer',verified_user_id=71 WHERE account_id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	path := accounts + "/" + a.ID
	var list []service.Account
	call("GET", accounts, "", 200, &list)
	if len(list) != 1 || !list[0].NeedsCredentials || list[0].CookieStatus != "anyrouter_cookie_required" {
		t.Fatal(list)
	}
	var test checkin.AccountTest
	call("POST", path+"/test", "", 200, &test)
	if test.Status != "anyrouter_cookie_required" || calls.Load() != 0 {
		t.Fatal(test)
	}
	var batch checkin.Batch
	call("POST", path+"/runs", "", 200, &batch)
	if len(batch.Accounts) != 1 || batch.Accounts[0].Reason != "anyrouter_cookie_required" || calls.Load() != 0 {
		t.Fatal(batch)
	}
	oldRun := batch.Accounts[0].ID
	for _, body := range []string{
		`{"access_token":"test-secret-access"}`,
		`{"cookie":"session=test-secret-cookie"}`,
		`{"cookie":"session=test-secret-cookie","remote_user_id":"72"}`,
		`{"cookie":"session=test-secret-cookie","remote_user_id":null}`,
	} {
		call("PUT", path+"/credential", body, 400, nil)
	}
	stored, err := service.AccountByID(t.Context(), runner.DB, a.ID)
	if err != nil || stored.Version != 1 || !bytes.Equal(stored.Box, box) {
		t.Fatal("invalid replacement changed legacy credential", err)
	}
	call("PUT", path+"/credential", `{"cookie":"session=test-secret-cookie","remote_user_id":"71"}`, 200, nil)
	list = nil
	call("GET", accounts, "", 200, &list)
	if len(list) != 1 || list[0].Version != 2 || list[0].AnyRouterAuth != anyrouter.CookieAuth || list[0].VerifiedUserID != 71 || list[0].RemoteUserID != 71 || list[0].NeedsCredentials {
		t.Fatal("replacement lost account binding or type")
	}
	call("PATCH", path, `{"remote_user_id":null}`, 400, nil)
	call("POST", path+"/test", "", 200, &test)
	if !test.SessionValid || posts.Load() != 0 {
		t.Fatal(test)
	}
	call("POST", path+"/runs", "", 200, &batch)
	if batch.NewlySigned != 1 || batch.Accounts[0].ID != oldRun || posts.Load() != 1 {
		t.Fatal(batch)
	}
	call("GET", fmt.Sprintf("/runs/%d", oldRun), "", 200, nil)
	before := calls.Load()
	call("GET", "/overview", "", 200, nil)
	call("GET", path+"/balance", "", 200, nil)
	call("POST", path+"/runs", "", 200, nil)
	if posts.Load() != 1 || calls.Load() != before {
		t.Fatal("page view or repeated check-in issued a network request")
	}
}
