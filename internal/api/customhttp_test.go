package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/checkin"
	"signplex/internal/service"
)

func TestCustomHTTPWebConfigurationAndEncryptedCredentials(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/app/sign" || r.Header.Get("Cookie") != "sid=test-secret-cookie" || r.Header.Get("X-CSRF-Token") != "test-secret-csrf" {
			t.Error("incorrect request")
		}
		io.WriteString(w, `{"success":true,"reward":"sid=test-secret-cookie","private":"test-secret-response"}`)
	}))
	defer upstream.Close()
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	config := `{"credential_fields":[{"name":"cookie","required":true},{"name":"csrf","required":false}],"headers":{"Cookie":"{{credentials.cookie}}","X-CSRF-Token":"{{credentials.csrf}}"},"submit":{"request":{"path":"/sign"},"success":{"field":"success","value":true},"reward_field":"private"},"reward":{"unit":"raw"}}`
	body := fmt.Sprintf(`{"name":"custom","base_url":%q,"kind":"custom-http","timezone":"UTC","default_cron":"0 8 * * *","allow_http":true,"custom_http":%s}`, upstream.URL+"/app", config)
	var site service.Site
	call("POST", "/sites", strings.Replace(body, config, "null", 1), 400, nil)
	call("POST", "/sites", strings.Replace(body, "/sign", "//outside.example/sign", 1), 400, nil)
	call("POST", "/sites", body, 201, &site)
	if site.Kind != "custom-http" || site.CustomHTTP == nil || site.ConfigRevision != 1 || site.CustomHTTP.Submit.Request.Method != "POST" {
		t.Fatal(site)
	}
	path := "/sites/" + site.ID + "/accounts"
	call("POST", path, `{"name":"bad","token":"test-secret-token"}`, 400, nil)
	call("POST", path, `{"name":"bad","custom_credentials":{}}`, 400, nil)
	call("POST", path, `{"name":"bad","custom_credentials":{"cookie":"test-secret-cookie","unknown":"x"}}`, 400, nil)
	call("POST", path, `{"name":"bad","custom_credentials":{"cookie":"test-secret-cookie"},"refresh_token":"test-secret-refresh"}`, 400, nil)
	credentials := `{"name":"one","custom_credentials":{"cookie":"sid=test-secret-cookie","csrf":"test-secret-csrf"}}`
	var a service.Account
	call("POST", path, credentials, 201, &a)
	if strings.Join(a.CustomCredentialFields, ",") != "cookie,csrf" || a.HasRefresh {
		t.Fatal(a)
	}
	call("POST", path, strings.Replace(credentials, "one", "two", 1), 409, nil)
	call("PATCH", "/sites/"+site.ID, `{"kind":"new-api"}`, 409, nil)
	call("PATCH", "/sites/"+site.ID, `{"custom_http":`+config+`}`, 200, &site)
	if site.ConfigRevision != 1 {
		t.Fatal("identical config changed revision")
	}
	var stored service.Account
	stored, err := service.AccountByID(t.Context(), runner.DB, a.ID)
	if err != nil || bytes.Contains(stored.Box, []byte("test-secret")) {
		t.Fatal("plaintext credential storage", err)
	}
	values, err := runner.CustomCredentials(stored)
	if err != nil || values["cookie"] != "sid=test-secret-cookie" || values["csrf"] != "test-secret-csrf" {
		t.Fatal("credentials failed to round trip", err)
	}
	var sessions int
	if err := runner.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM sub2api_sessions)+(SELECT COUNT(*) FROM anyrouter_sessions)+(SELECT COUNT(*) FROM agentrouter_sessions)`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatal("unexpected managed session", sessions, err)
	}
	account := path + "/" + a.ID
	var test checkin.AccountTest
	call("POST", account+"/test", "", 200, &test)
	if test.Status != "custom_config_valid" || calls.Load() != 0 {
		t.Fatal(test)
	}
	call("GET", "/overview", "", 200, nil)
	call("GET", account+"/balance", "", 200, nil)
	call("GET", path, "", 200, nil)
	if calls.Load() != 0 {
		t.Fatal("page view made an upstream request")
	}
	// A misconfigured reward mapping must still filter an echoed credential.
	config = strings.Replace(config, `"reward_field":"private"`, `"reward_field":"reward"`, 1)
	call("PATCH", "/sites/"+site.ID, `{"custom_http":`+config+`}`, 200, &site)
	batch := finishRun(t, call, account)
	if batch.Completed != 1 || batch.Accounts[0].State != "signed" || batch.Accounts[0].RewardValue != nil || calls.Load() != 1 {
		t.Fatal(batch)
	}
	call("GET", "/overview", "", 200, nil)
	call("GET", account+"/balance", "", 200, nil)
	if calls.Load() != 1 {
		t.Fatal("balance read on page view")
	}
	call("PUT", account+"/credential", `{"custom_credentials":{"csrf":"test-secret-new"}}`, 400, nil)
	call("PUT", account+"/credential", `{"custom_credentials":{"cookie":"sid=test-secret-replacement"}}`, 200, nil)
	var list []service.Account
	call("GET", path, "", 200, &list)
	if len(list) != 1 || list[0].Version != 2 || strings.Join(list[0].CustomCredentialFields, ",") != "cookie" {
		t.Fatal("credential metadata not replaced", list)
	}
	stored, err = service.AccountByID(t.Context(), runner.DB, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	values, err = runner.CustomCredentials(stored)
	if err != nil || len(values) != 1 || values["csrf"] != "" {
		t.Fatal("retained old optional secret", err)
	}
}

func TestCustomHTTPRetryAPIWithoutStatusQuery(t *testing.T) {
	var submissions atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected read without configured status query")
		}
		if submissions.Add(1) == 1 {
			w.WriteHeader(503)
			io.WriteString(w, `{}`)
			return
		}
		io.WriteString(w, `{"success":true,"reward":150000}`)
	}))
	defer upstream.Close()
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"retry","base_url":%q,"kind":"custom-http","timezone":"UTC","default_cron":"0 0 1 1 *","allow_http":true,"custom_http":{"credential_fields":[],"submit":{"request":{"path":"/sign"},"success":{"field":"success","value":true},"reward_field":"reward"},"reward":{"unit":"raw"}}}`, upstream.URL), 201, &site)
	var a service.Account
	path := "/sites/" + site.ID + "/accounts"
	call("POST", path, `{"name":"A","custom_credentials":{}}`, 201, &a)
	batch := finishRun(t, call, path+"/"+a.ID)
	if len(batch.Accounts) != 1 || batch.Accounts[0].State != "failed" || batch.Accounts[0].NextTry == nil {
		t.Fatal(batch)
	}
	runPath := fmt.Sprintf("/runs/%d", batch.Accounts[0].ID)
	var run checkin.Run
	call("POST", runPath+"/verify", "", 200, &run)
	if run.State != "failed" || run.NextTry == nil || submissions.Load() != 1 {
		t.Fatal("inspection changed retry plan", run)
	}
	var snapshot overview
	call("GET", "/overview", "", 200, &snapshot)
	if snapshot.Sites[0].TodayRetries[a.ID] != *run.NextTry || snapshot.Activity[6].Failed != 0 {
		t.Fatal("retry reported as final failure", snapshot)
	}
	call("POST", runPath+"/retry", "", 200, &run)
	if run.State != "signed" || run.ExecutionCount != 2 || run.NextTry != nil || submissions.Load() != 2 {
		t.Fatal(run)
	}
	call("GET", runPath, "", 200, &run)
	if len(run.Attempts) != 5 || run.Attempts[4].ExecutionNo != 2 || run.Attempts[4].TriggerMode != "manual" {
		t.Fatal("retry history incomplete", run)
	}
	run = checkin.Run{}
	call("POST", runPath+"/retry", "", 200, &run)
	if submissions.Load() != 2 || run.NewlySigned {
		t.Fatal("success was resubmitted", run)
	}
	call("POST", "/runs/0/retry", "", 400, nil)
	call("POST", "/runs/99999/retry", "", 404, nil)
}
