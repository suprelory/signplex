package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/newapi"
	"signplex/internal/service"
)

func TestProxyManagementAndAccountRouting(t *testing.T) {
	ctx := t.Context()
	runner := testRunner(t)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC).Unix())
	runner.Now = func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
	runner.Client = newapi.New(nil, runner.UserAgent)
	h := New(runner, "")
	const password = "test-proxy-password"
	type object = map[string]any
	call := func(method, path string, data any, want int, result any) []byte {
		t.Helper()
		body, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://localhost/api/v1"+path, bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:4321"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if bytes.Contains(w.Body.Bytes(), []byte(password)) || w.Code != want {
			t.Fatalf("%s %s returned HTTP %d or disclosed proxy credentials", method, path, w.Code)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.Bytes()
	}

	var mu sync.Mutex
	var visits []string
	signed := make(map[string]string)
	node := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			visits = append(visits, name)
			pass := password
			if name == "A2" {
				pass = "changed-" + password
			}
			auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:"+pass))
			if name == "public" || name == "direct" {
				auth = ""
			}
			if r.Header.Get("Proxy-Authorization") != auth || r.URL.IsAbs() != (name != "direct") {
				t.Error("unexpected forwarding target or proxy credentials")
			}
			token := r.Header.Get("Authorization")
			switch r.URL.Path {
			case "/api/status", "/logo.svg":
				if token != "" || r.Header.Get("New-Api-User") != "" {
					t.Error("site metadata received an account header")
				}
				if r.URL.Path == "/logo.svg" {
					w.Header().Set("Content-Type", "image/svg+xml")
					fmt.Fprint(w, sampleIconForProxy)
				} else {
					rate := 100
					if name == "A1" {
						rate = 25
					}
					if name == "A2" {
						rate = 50
					}
					fmt.Fprintf(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":%d,"logo":"/logo.svg"}}`, rate)
				}
			case "/api/user/self":
				fmt.Fprint(w, `{"success":true,"data":{"quota":200}}`)
			case "/api/user/checkin":
				day := runner.Now().Format(time.DateOnly)
				if token != "Bearer account-one" && token != "Bearer account-two" {
					t.Error("unexpected account credential")
				}
				if r.Method == "POST" {
					signed[token] = day
					if token == "Bearer account-one" {
						http.Error(w, "lost receipt", 502)
					} else {
						fmt.Fprintf(w, `{"success":true,"data":{"checkin_date":%q,"quota_awarded":1}}`, day)
					}
				} else if signed[token] == day {
					fmt.Fprintf(w, `{"success":true,"data":{"stats":{"checked_in_today":true,"records":[{"checkin_date":%q,"quota_awarded":1}]}}}`, day)
				} else {
					fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	check := func(count int, want string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(visits) != count {
			t.Fatalf("got visits %v, want %d", visits, count)
		}
		for _, name := range visits {
			if name != want {
				t.Fatalf("expected %s, got %v", want, visits)
			}
		}
		visits = nil
	}
	direct := node("direct")
	endpoint := func(server *httptest.Server, pass string) string {
		return strings.Replace(server.URL, "://", "://user:"+pass+"@", 1)
	}
	makeProxy := func(name string, server *httptest.Server) service.Proxy {
		t.Helper()
		var p service.Proxy
		call("POST", "/proxies", object{"name": name, "url": endpoint(server, password)}, 201, &p)
		return p
	}
	a1 := node("A1")
	a := makeProxy("A", a1)
	b := makeProxy("B", node("B"))
	if !a.Authenticated || a.Address != a1.URL || a.ID == "" || a.Revision != 1 {
		t.Fatal("unexpected proxy metadata")
	}
	var encrypted []byte
	if err := runner.DB.QueryRow("SELECT endpoint_box FROM proxies WHERE id=?", a.ID).Scan(&encrypted); err != nil || bytes.Contains(encrypted, []byte(password)) {
		t.Fatal("proxy URL is not sealed")
	}
	for _, invalid := range []object{
		{"name": "empty"}, {"name": "empty", "url": ""},
		{"name": "multiple", "nodes": []object{{"url": a.Address}, {"url": b.Address}}},
		{"name": "multiple", "url": []string{a.Address, b.Address}},
		{"name": "multiple", "url": a.Address + "\n" + b.Address},
	} {
		call("POST", "/proxies", invalid, 400, nil)
	}
	call("POST", "/proxies", object{"name": a.Name, "url": b.Address}, 409, nil)
	var listed []service.Proxy
	call("GET", "/proxies", nil, 200, &listed)
	if len(listed) != 2 || listed[0] != a || listed[1] != b {
		t.Fatal("unexpected proxy list")
	}
	var site service.Site
	call("POST", "/sites", object{"name": "test", "timezone": "UTC", "default_cron": "0 8 * * *", "base_url": direct.URL, "allow_http": true, "proxy_id": a.ID}, 201, &site)
	path := "/sites/" + site.ID
	var one, two service.Account
	call("POST", path+"/accounts", object{"name": "one", "token": "account-one"}, 201, &one)
	call("POST", path+"/accounts", object{"name": "two", "token": "account-two", "proxy_id": b.ID}, 201, &two)
	first, second := path+"/accounts/"+one.ID, path+"/accounts/"+two.ID
	call("GET", "/overview", nil, 200, nil)
	call("DELETE", "/proxies/"+a.ID, nil, 409, nil)
	call("DELETE", "/proxies/"+b.ID, nil, 409, nil)
	call("PATCH", first, object{"proxy_id": "missing"}, 400, nil)
	call("GET", path+"/icon", nil, 200, nil)
	check(2, "A1")
	var test checkin.AccountTest
	call("POST", first+"/test", nil, 200, &test)
	if test.Status != "ready" {
		t.Fatal(test.Status)
	}
	check(2, "A1")
	var balance service.AccountBalance
	call("GET", second+"/balance", nil, 200, &balance)
	if balance.USD != nil {
		t.Fatal("unexpected balance before check-in")
	}
	check(0, "")
	run := func(method, path, _ string, want int, out any) { call(method, path, nil, want, out) }
	batch := finishRun(t, run, first)
	if len(batch.Accounts) != 1 || batch.Accounts[0].State != "confirmed" || batch.Accounts[0].RewardValue == nil || *batch.Accounts[0].RewardValue != "0.040000" || batch.NewRewardUSD == nil || *batch.NewRewardUSD != "0" {
		t.Fatal("expected read-only reconciliation")
	}
	check(5, "A1")
	if _, err := runner.DB.Exec("UPDATE accounts SET next_due_at=? WHERE id=?", runner.Now().Unix(), two.ID); err != nil {
		t.Fatal(err)
	}
	scheduled, err := runner.Execute(ctx, "", "", true)
	if err != nil || scheduled.NewlySigned != 1 || scheduled.NewRewardUSD == nil || *scheduled.NewRewardUSD != "0.01" {
		t.Fatalf("scheduled check-in: %v %+v", err, scheduled.Summary)
	}
	check(4, "B")
	call("GET", second+"/balance", nil, 200, &balance)
	if balance.USD == nil || *balance.USD != "2.000000" {
		t.Fatal("scheduled balance used the wrong node")
	}
	check(0, "")

	// Legacy receipts use the applicable account route even when both share a base URL.
	if _, err := runner.DB.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,reward_quota,created_at,updated_at)
		SELECT id,'2026-11-27','UTC','scheduled','signed',1,0,0 FROM accounts WHERE site_id=?`, site.ID); err != nil {
		t.Fatal(err)
	}
	var history struct {
		Items []checkin.Run `json:"items"`
	}
	call("GET", "/runs?day=2026-11-27&account_id="+two.ID, nil, 200, &history)
	check(1, "B")
	call("GET", "/runs?day=2026-11-27", nil, 200, &history)
	if len(history.Items) != 2 {
		t.Fatalf("legacy rows %d", len(history.Items))
	}
	want := map[string]string{one.ID: "0.040000", two.ID: "0.010000"}
	for _, run := range history.Items {
		if run.RewardSource != "current_rate_usd" || run.RewardValue == nil || *run.RewardValue != want[run.AccountID] {
			t.Fatalf("legacy reward on wrong route: %+v", run)
		}
	}
	check(1, "A1")
	call("GET", "/runs?day=2026-11-27", nil, 200, &history)
	check(0, "")

	proxyPath := "/proxies/" + a.ID
	rename := object{"name": "A edited", "revision": a.Revision}
	call("PUT", proxyPath, object{"name": "A", "url": "ftp://user:" + password + "@localhost"}, 400, nil)
	var edited service.Proxy
	call("PUT", proxyPath, rename, 200, &edited)
	if edited.ID != a.ID || edited.Revision != a.Revision+1 || edited.Address != a.Address || !edited.Authenticated {
		t.Fatal("renaming changed proxy details")
	}
	call("PUT", proxyPath, rename, 409, nil)
	call("PATCH", second, object{"proxy_id": nil}, 200, nil)
	call("POST", second+"/test", nil, 200, nil)
	check(2, "A1")
	call("GET", first+"/balance", nil, 200, &balance)
	if balance.USD == nil || *balance.USD != "8.000000" {
		t.Fatal("confirmed check-in did not save the balance")
	}
	check(0, "")
	a2 := node("A2")
	call("PUT", proxyPath, object{"name": edited.Name, "revision": edited.Revision, "url": endpoint(a2, "changed-"+password)}, 200, &edited)
	if edited.ID != a.ID || edited.Revision != a.Revision+2 || edited.Address != a2.URL || !edited.Authenticated {
		t.Fatal("replacing the endpoint changed the proxy identity or failed to update metadata")
	}
	call("GET", path+"/icon", nil, 200, nil)
	check(2, "A2")
	call("GET", first+"/balance", nil, 200, &balance)
	if balance.USD == nil || *balance.USD != "8.000000" {
		t.Fatal("changing the proxy discarded the most recent balance")
	}
	check(0, "")
	clock.Add(86400)
	finishRun(t, run, first)
	check(5, "A2")
	call("GET", first+"/balance", nil, 200, &balance)
	if balance.USD == nil || *balance.USD != "4.000000" {
		t.Fatal("balance used a cached rate from the previous endpoint")
	}
	check(0, "")
	call("POST", second+"/test", nil, 200, nil)
	check(2, "A2")
	public := node("public")
	call("PUT", proxyPath, object{"name": edited.Name, "revision": edited.Revision, "url": public.URL}, 200, &edited)
	if edited.Authenticated || edited.Address != public.URL {
		t.Fatal("an unauthenticated replacement retained the previous credentials")
	}
	call("POST", second+"/test", nil, 200, nil)
	check(2, "public")
	call("DELETE", "/proxies/"+b.ID, nil, 204, nil)
	dead := node("offline")
	dead.Close()
	offline := makeProxy("offline", dead)
	call("PATCH", path, object{"proxy_id": offline.ID}, 200, nil)
	call("POST", first+"/test", nil, 200, &test)
	if test.Status != "proxy_unavailable" {
		t.Fatalf("offline proxy: %s", test.Status)
	}
	check(0, "")
	call("PATCH", path, object{"proxy_id": ""}, 200, nil)
	call("POST", first+"/test", nil, 200, nil)
	check(2, "direct")
	call("DELETE", proxyPath, nil, 204, nil)
}

const sampleIconForProxy = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16"/></svg>`
