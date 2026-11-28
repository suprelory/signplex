package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/agentrouter"
	"signplex/internal/checkin"
	"signplex/internal/service"
)

func TestAgentRouterWebCredentialLifecycleAndBalances(t *testing.T) {
	var posts atomic.Int32
	var expired atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/api/user/login":
			posts.Add(1)
			var v agentrouter.Credentials
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&v) != nil || v.Username != "test-secret-Member" {
				t.Error("wrong login")
			}
			if v.Password == "test-secret-old" {
				fmt.Fprint(w, `{"success":false,"message":"invalid password"}`)
				return
			}
			if v.Password != " test-secret-新密码 " {
				t.Error("password whitespace or unicode changed")
			}
			w.Header().Add("Set-Cookie", "session=test-secret-cookie; Path=/app")
			fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
		case "/app/api/user/self":
			c, err := r.Cookie("session")
			if err != nil || c.Value != "test-secret-cookie" || r.Method != "GET" {
				t.Error("missing private session")
			}
			if expired.Load() {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":"9007199254740993","quota":750000,"private":"test-secret-extra"}}`)
		case "/app/api/log/self/":
			if r.Header.Get("New-API-User") != "9007199254740993" {
				t.Error("ID precision")
			}
			fmt.Fprint(w, `{"success":true,"data":{"items":[]}}`)
		case "/app/api/status":
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("New-API-User") != "" {
				t.Error("authenticated public request")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":0}}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer up.Close()
	runner := testRunner(t)
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"Agent","kind":"agentrouter","base_url":%q,"allow_http":true,"timezone":"UTC","default_cron":"0 8 * * *"}`, up.URL+"/app"), 201, &site)
	path := "/sites/" + site.ID + "/accounts"
	for _, input := range []string{`{"name":"bad","username":"member","password":"  "}`, `{"name":"bad","password":"secret"}`, `{"name":"bad","username":" " ,"password":"secret"}`, `{"name":"bad","username":"x","password":"pw","cookie":"s=1"}`, `{"name":"bad","username":"x","password":"pw","remote_user_id":"3"}`, `{"name":"bad","username":"x","password":"pw","auth_token":"t"}`} {
		call("POST", path, input, 400, nil)
	}
	var a service.Account
	call("POST", path, `{"name":"work","username":" test-secret-Member ","password":"test-secret-old"}`, 201, &a)
	call("POST", path, `{"name":"duplicate","username":"test-secret-Member","password":"other"}`, 409, nil)
	call("POST", path, `{"name":"other","username":"test-secret-Other","password":"test-secret-old"}`, 201, nil)
	acct := path + "/" + a.ID
	call("PATCH", acct, `{"username":"another"}`, 400, nil)
	call("PATCH", acct, `{"remote_user_id":"9"}`, 400, nil)
	call("PATCH", "/sites/"+site.ID, `{"kind":"anyrouter"}`, 409, nil)
	read := func() service.AgentBalance {
		t.Helper()
		var b service.AgentBalance
		call("GET", acct+"/balance", "", 200, &b)
		return b
	}
	call("GET", "/overview", "", 200, nil)
	var preview checkin.AccountTest
	call("POST", acct+"/test", "", 200, &preview)
	if b := read(); b.USD != nil || b.Reason != "session_missing" || preview.Status != "session_missing" || posts.Load() != 0 {
		t.Fatal(b, preview)
	}
	var batch checkin.Batch
	call("POST", acct+"/runs", "", 200, &batch)
	if batch.Accounts[0].State != "needs_action" || batch.Accounts[0].Reason != "password_rejected" {
		t.Fatal(batch)
	}
	detail := fmt.Sprintf("/runs/%d", batch.Accounts[0].ID)
	call("POST", detail+"/verify", "", 200, nil)
	call("POST", acct+"/runs", "", 200, nil)
	call("PUT", acct+"/credential", `{"password":"  "}`, 400, nil)
	call("PUT", acct+"/credential", `{"username":"test-secret-Other","password":"new"}`, 409, nil)
	call("PUT", acct+"/credential", `{"password":" test-secret-新密码 "}`, 200, nil)
	call("GET", "/overview", "", 200, nil)
	if posts.Load() != 1 {
		t.Fatal("read or save caused a login")
	}
	call("POST", acct+"/runs", "", 200, &batch)
	if batch.Completed != 1 || batch.NewQuota != 0 || batch.NewlySigned != 0 || batch.Accounts[0].RewardValue != nil {
		t.Fatal(batch)
	}
	call("GET", detail, "", 200, nil)
	call("POST", acct+"/test", "", 200, &preview)
	b := read()
	if !preview.SessionValid || preview.VerifiedUserID != 9007199254740993 || b.Stale || b.USD == nil || *b.USD != "1.500000" || b.At == nil || b.RateSource != "agentrouter_default" {
		t.Fatal(preview, b)
	}
	var primary, derived []byte
	if err := runner.DB.QueryRow("SELECT a.token_box,k.session_box FROM accounts a JOIN agentrouter_sessions k ON k.account_id=a.id WHERE a.id=?", a.ID).Scan(&primary, &derived); err != nil || len(derived) == 0 || bytes.Contains(derived, []byte("test-secret")) || bytes.Contains(primary, []byte("test-secret")) {
		t.Fatal("invalid credential storage", err)
	}
	if _, err := runner.Vault.Token("agentrouter/password/"+site.ID, a.ID, derived); err == nil {
		t.Fatal("session and password share encryption purpose")
	}
	expired.Store(true)
	stale := read()
	if !stale.Stale || stale.Reason != "session_expired" || stale.USD == nil || *stale.USD != *b.USD || *stale.At != *b.At {
		t.Fatal(stale)
	}
	call("POST", acct+"/test", "", 200, &preview)
	if preview.Status != "session_expired" {
		t.Fatal(preview)
	}
	call("PUT", acct+"/credential", `{"username":"test-secret-Renamed","password":"test-secret-new"}`, 200, nil)
	if b := read(); b.USD != nil || b.At != nil || b.Version != 3 || b.Stale {
		t.Fatal("stale balance after credential change", b)
	}
	call("GET", path, "", 200, nil)
	if posts.Load() != 2 || strings.Contains(logs.String(), "test-secret") {
		t.Fatal("unexpected login or unsanitized logger")
	}
}
