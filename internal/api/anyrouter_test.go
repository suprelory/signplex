package api

import (
	"bytes"
	"testing"

	"signplex/internal/service"
)

func TestAnyRouterOnlyAcceptsAccessTokenAndUserID(t *testing.T) {
	runner := testRunner(t)
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", `{"name":"router","kind":"anyrouter","base_url":"https://router.example","timezone":"UTC","default_cron":"0 8 * * *"}`, 201, &site)
	base := "/sites/" + site.ID
	call("PATCH", base, `{"anyrouter":{"status_path":"/state"}}`, 400, nil)
	accounts := base + "/accounts"
	for _, body := range []string{
		`{"name":"one","access_token":"test-secret-token"}`,
		`{"name":"one","access_token":"test-secret-token","remote_user_id":null}`,
		`{"name":"one","access_token":"test-secret-token","remote_user_id":"0"}`,
		`{"name":"one","access_token":"Bearer ","remote_user_id":"71"}`,
		`{"name":"one","access_token":"test-secret\r\nHeader: x","remote_user_id":"71"}`,
		`{"name":"one","token":"test-secret-token","remote_user_id":"71"}`,
		`{"name":"one","cookie":"session=test-secret-cookie","remote_user_id":"71"}`,
		`{"name":"one","access_token":"test-secret-token","cookie":"session=mixed","remote_user_id":"71"}`,
		`{"name":"one","access_token":"test-secret-token","token":"test-secret-mixed","remote_user_id":"71"}`,
		`{"name":"one","access_token":"test-secret-token","auth_token":"test-secret-mixed","remote_user_id":"71"}`,
	} {
		call("POST", accounts, body, 400, nil)
	}
	var account service.Account
	call("POST", accounts, `{"name":"one","access_token":"Bearer test-secret-token","remote_user_id":"9007199254740993"}`, 201, &account)
	call("POST", accounts, `{"name":"duplicate","access_token":"test-secret-token","remote_user_id":"9007199254740993"}`, 409, nil)
	one := accounts + "/" + account.ID
	before, err := service.AccountByID(t.Context(), runner.DB, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	call("PATCH", base, `{"kind":"new-api"}`, 409, nil)
	call("PATCH", one, `{"remote_user_id":null}`, 400, nil)
	for _, body := range []string{
		`{"cookie":"session=test-secret-cookie"}`,
		`{"token":"test-secret-token"}`,
		`{"access_token":"test-secret-next","remote_user_id":null}`,
		`{"access_token":"test-secret-next","remote_user_id":"0"}`,
	} {
		call("PUT", one+"/credential", body, 400, nil)
	}
	after, err := service.AccountByID(t.Context(), runner.DB, account.ID)
	if err != nil || after.Version != 1 || after.RemoteUserID != 9007199254740993 || !bytes.Equal(before.Box, after.Box) {
		t.Fatal("invalid replacement changed credential", err)
	}
	call("PUT", one+"/credential", `{"access_token":"test-secret-next"}`, 200, nil)
	var list []service.Account
	call("GET", accounts, "", 200, &list)
	if len(list) != 1 || list[0].Version != 2 || list[0].RemoteUserID != 9007199254740993 || list[0].SessionStatus != "unverified" || list[0].CredentialUpdated == nil {
		t.Fatal(list)
	}
}
