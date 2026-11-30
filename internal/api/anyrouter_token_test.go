package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
)

func TestAnyRouterAccessTokenCheckinAndProtection(t *testing.T) {
	challenge, err := os.ReadFile("../acw/testdata/anyrouter_status.html")
	if err != nil {
		t.Fatal(err)
	}
	runner := testRunner(t)
	day := runner.Now().UTC().Format(time.DateOnly)
	var posts, shields atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panel/api/status" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("New-Api-User") != "" {
				t.Error("public request carried account identity")
			}
		} else if r.Header.Get("Authorization") != "Bearer test-secret-access==" || r.Header.Get("New-Api-User") != "71" {
			t.Error("incorrect access token or user ID")
		}
		if _, err := r.Cookie("session"); err == nil {
			t.Error("token request adopted an authentication cookie")
		}
		cookie, cookieErr := r.Cookie("acw_sc__v2")
		if cookieErr != nil || cookie.Value != "6b0ce74aef3e7fd6b44087d94209dca32ed1f590" {
			shields.Add(1)
			if r.Method != "GET" {
				t.Error("POST was sent without prepared protection")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test-secret-anonymous", Path: "/"})
			w.WriteHeader(http.StatusForbidden)
			w.Write(challenge)
			return
		}
		switch r.URL.Path {
		case "/panel/api/user/self":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test-secret-rotation", Path: "/"})
			fmt.Fprint(w, `{"success":true,"data":{"id":71,"quota":1000000}}`)
		case "/panel/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":1000000}}`)
		case "/panel/api/user/checkin":
			if r.Method == "POST" {
				body, _ := io.ReadAll(r.Body)
				if len(body) != 0 {
					t.Error("new check-in should use an empty body")
				}
				posts.Add(1)
				fmt.Fprintf(w, `{"success":true,"message":"签到成功","data":{"checkin_date":%q,"quota_awarded":42}}`, day)
			} else {
				if r.URL.Query().Get("month") != day[:7] {
					t.Error("missing check-in month")
				}
				records := "[]"
				if posts.Load() != 0 {
					records = fmt.Sprintf(`[{"checkin_date":%q,"quota_awarded":42}]`, day)
				}
				fmt.Fprintf(w, `{"success":true,"data":{"stats":{"checked_in_today":%t,"records":%s}}}`, posts.Load() != 0, records)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	call := credentialRequest(t, New(runner, ""))
	var site service.Site
	call("POST", "/sites", fmt.Sprintf(`{"name":"upgraded","kind":"anyrouter","base_url":%q,"timezone":"UTC","default_cron":"0 8 * * *","allow_http":true}`, upstream.URL+"/panel"), 201, &site)
	accounts := "/sites/" + site.ID + "/accounts"
	var account service.Account
	call("POST", accounts, `{"name":"one","access_token":"Bearer test-secret-access==","remote_user_id":"71"}`, 201, &account)
	stored, err := service.AccountByID(t.Context(), runner.DB, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored.Box, []byte("test-secret-access")) {
		t.Fatal("token stored in plaintext")
	}
	call("POST", accounts, `{"name":"duplicate","access_token":"test-secret-access==","remote_user_id":"71"}`, 409, nil)
	one := accounts + "/" + account.ID
	var test checkin.AccountTest
	call("POST", one+"/test", "", 200, &test)
	if test.Status != "ready" || !test.SessionValid || test.HasStatusQuery == nil || !*test.HasStatusQuery || posts.Load() != 0 {
		t.Fatal(test)
	}
	var batch checkin.Batch
	call("POST", one+"/runs", "", 200, &batch)
	if batch.Completed != 1 || batch.NewlySigned != 1 || batch.NewQuota != 42 || batch.NewRewardUSD == nil || *batch.NewRewardUSD != "0.000042" || posts.Load() != 1 || batch.Accounts[0].ReceiptOnly || batch.Accounts[0].RewardSource != "quota_usd" || batch.Accounts[0].RewardValue == nil || *batch.Accounts[0].RewardValue != "0.000042" {
		t.Fatal(batch, posts.Load())
	}
	var balance service.AccountBalance
	call("GET", one+"/balance", "", 200, &balance)
	if balance.USD == nil || *balance.USD != "1.000000" || balance.RateSource != "site" {
		t.Fatal(balance)
	}
	after, err := service.AccountByID(t.Context(), runner.DB, account.ID)
	if err != nil || !bytes.Equal(stored.Box, after.Box) || after.Version != 1 || after.VerifiedUserID != 71 {
		t.Fatal("response cookies overwrote access token or identity", err)
	}
	call("GET", "/overview", "", 200, nil)
	call("POST", one+"/runs", "", 200, nil)
	if posts.Load() != 1 || shields.Load() != 3 {
		t.Fatal("unexpected replay or challenge count", posts.Load(), shields.Load())
	}
	call("PUT", one+"/credential", `{"access_token":"test-secret-next","remote_user_id":"72"}`, 400, nil)
	call("PUT", one+"/credential", `{"access_token":"test-secret-next","remote_user_id":"71"}`, 200, nil)
	after, err = service.AccountByID(t.Context(), runner.DB, account.ID)
	if err != nil || after.Version != 2 || after.VerifiedUserID != 71 {
		t.Fatal("replacement lost the account binding", err)
	}
}
