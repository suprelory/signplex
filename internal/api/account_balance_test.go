package api

import (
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

func TestAccountBalanceScopeAndCredentials(t *testing.T) {
	var requests atomic.Int32
	var eastRates atomic.Int32
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC).Unix())
	now := func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.UserAgent() != "Balance-Test/1" {
			t.Error("unexpected method or User-Agent")
		}
		if strings.HasSuffix(r.URL.Path, "/api/user/checkin") {
			if r.Method == http.MethodPost {
				fmt.Fprintf(w, `{"success":true,"data":{"checkin_date":%q,"quota_awarded":1}}`, now().Format(time.DateOnly))
			} else {
				fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`)
			}
			return
		}
		if r.Method != http.MethodGet {
			t.Error("expected a read-only balance or status request")
		}
		wantUserID := ""
		if r.URL.Path == "/east/api/user/self" {
			wantUserID = "97531"
		}
		if got := r.Header.Get("New-Api-User"); got != wantUserID {
			t.Errorf("%s sent New-Api-User %q, want %q", r.URL.Path, got, wantUserID)
		}
		switch r.URL.Path + " " + r.Header.Get("Authorization") {
		case "/east/api/status ":
			eastRates.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":500000}}`))
		case "/west/api/status ":
			_, _ = w.Write([]byte(`{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":2.5,"quota_display_type":"CNY","usd_exchange_rate":7}}`))
		case "/unpriced/api/status ":
			_, _ = w.Write([]byte(`{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false}}`))
		case "/east/api/user/self Bearer first":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":0,"used_quota":123,"email":"private@example.invalid"}}`))
		case "/east/api/user/self Bearer rotated":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":9223372036854775807}}`))
		case "/west/api/user/self Bearer wallet-only":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"code":"ACCESS_TOKEN_SCOPE_DENIED"}`))
		case "/west/api/user/self Bearer missing":
			_, _ = w.Write([]byte(`{"success":true,"data":{"used_quota":42}}`))
		case "/west/api/user/self Bearer valid", "/unpriced/api/user/self Bearer valid":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota":3}}`))
		default:
			t.Error("unexpected site or account on balance request")
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	runner := testRunner(t)
	runner.Store.Now = now
	ctx := t.Context()
	runner.Client = newapi.New(nil, runner.UserAgent)
	if _, err := runner.SetUserAgent(ctx, "Balance-Test/1"); err != nil {
		t.Fatal(err)
	}
	add := func(name, token string, userID int64) (string, string) {
		t.Helper()
		s, err := runner.AddSite(ctx, name, upstream.URL+"/"+name, "UTC", "0 7 * * *", 0, true, "")
		if err != nil {
			t.Fatal(err)
		}
		a, err := runner.CreateAccount(ctx, s.ID, "same name", "", userID, "", service.AccountTokens{Token: token})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID, a.ID
	}
	east, a := add("east", "first", 97531)
	west, b := add("west", "wallet-only", 0)
	unpriced, c := add("unpriced", "valid", 0)
	get := func(h http.Handler, site, account string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/v1/sites/"+site+"/accounts/"+account+"/balance", nil)
		r.RemoteAddr = "127.0.0.1:3000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got HTTP %d, want %d", w.Code, want)
		}
		return w
	}
	h := New(runner, "")
	get(New(runner, "admin"), east, a, 401)
	get(h, west, a, 404)
	get(h, east, a, 200)
	if requests.Load() != 0 {
		t.Fatal("unauthorized balance lookup reached upstream")
	}
	check := func(site, account, quota, usd, reason string, version int) {
		t.Helper()
		batch, err := runner.Execute(ctx, "", account, false)
		if err != nil || batch.NewlySigned != 1 {
			t.Fatal(batch, err)
		}
		response := get(h, site, account, 200)
		var result struct {
			Quota   json.RawMessage `json:"quota"`
			USD     json.RawMessage `json:"balance_usd"`
			Reason  string          `json:"reason"`
			Version int             `json:"credential_version"`
			At      *int64          `json:"balance_at"`
		}
		decoder := json.NewDecoder(response.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if string(result.Quota) != quota || string(result.USD) != usd || result.Reason != reason || result.Version != version {
			t.Fatalf("unexpected balance response: %+v", result)
		}
	}
	check(east, a, `"0"`, `"0.000000"`, "", 1)
	check(west, b, "null", "null", "scope_denied", 1)
	check(unpriced, c, `"3"`, "null", "quota_rate_unavailable", 1)
	if err := runner.SetCredentials(ctx, a, service.AccountTokens{Token: "rotated"}); err != nil {
		t.Fatal(err)
	}
	clock.Add(86400)
	check(east, a, `"9223372036854775807"`, `"18446744073709.551614"`, "", 2)
	if eastRates.Load() != 2 {
		t.Fatalf("expected one capability probe per check-in and no extra rate lookup, got %d", eastRates.Load())
	}
	if err := runner.SetCredentials(ctx, b, service.AccountTokens{Token: "missing"}); err != nil {
		t.Fatal(err)
	}
	check(west, b, "null", "null", "invalid_response", 2)
	if err := runner.SetCredentials(ctx, b, service.AccountTokens{Token: "valid"}); err != nil {
		t.Fatal(err)
	}
	clock.Add(86400)
	check(west, b, `"3"`, `"1.200000"`, "", 3)
}

type balanceFixture struct {
	checkin.Runner
	account service.Account
	clock   atomic.Int64
	already atomic.Bool
	denied  atomic.Bool
	posts   atomic.Int32
	reads   atomic.Int32
}

func newBalanceFixture(t *testing.T, profile http.HandlerFunc) *balanceFixture {
	t.Helper()
	f := &balanceFixture{Runner: testRunner(t)}
	f.clock.Store(time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC).Unix())
	f.Store.Now = func() time.Time { return time.Unix(f.clock.Load(), 0).UTC() }
	f.Client = newapi.New(nil, f.UserAgent)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":500000}}`)
		case "/api/user/checkin":
			day := f.Now().Format(time.DateOnly)
			switch {
			case f.denied.Load():
				w.WriteHeader(http.StatusUnauthorized)
			case r.Method == http.MethodPost:
				f.posts.Add(1)
				fmt.Fprintf(w, `{"success":true,"data":{"checkin_date":%q,"quota_awarded":1}}`, day)
			case f.already.Load():
				fmt.Fprintf(w, `{"success":true,"data":{"stats":{"checked_in_today":true,"records":[{"checkin_date":%q,"quota_awarded":1}]}}}`, day)
			default:
				fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`)
			}
		case "/api/user/self":
			f.reads.Add(1)
			profile(w, r)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
		}
	}))
	t.Cleanup(up.Close)
	site, err := f.AddSite(t.Context(), "site", up.URL, "UTC", "0 8 * * *", 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	f.account, err = f.CreateAccount(t.Context(), site.ID, "one", "", 0, "", service.AccountTokens{Token: "first"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestBalanceOnlyRefreshesAfterSuccessfulCheckin(t *testing.T) {
	var offline atomic.Bool
	f := newBalanceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"quota":750000}}`)
	})
	call := credentialRequest(t, New(f.Runner, ""))
	path := "/sites/" + f.account.SiteID + "/accounts/" + f.account.ID
	balance := func() service.AccountBalance {
		t.Helper()
		var b service.AccountBalance
		call("GET", path+"/balance", "", 200, &b)
		return b
	}
	schedule := func() checkin.Run {
		t.Helper()
		if _, err := f.DB.Exec("UPDATE accounts SET next_due_at=?,next_scheduled_at=? WHERE id=?", f.Now().Unix(), f.Now().Unix(), f.account.ID); err != nil {
			t.Fatal(err)
		}
		b, err := f.Execute(t.Context(), "", "", true)
		if err != nil || len(b.Accounts) != 1 {
			t.Fatal(b, err)
		}
		return b.Accounts[0]
	}
	call("POST", path+"/test", "", 200, nil)
	call("POST", path+"/balance/refresh", `{"force":true}`, 404, nil)
	call("GET", "/overview", "", 200, nil)
	if b := balance(); b.USD != nil || b.At != nil || b.Version != 1 || f.reads.Load() != 0 {
		t.Fatal("read before the first check-in", b)
	}
	run := schedule()
	var overview overview
	call("GET", "/overview", "", 200, &overview)
	first := overview.Balances[f.account.ID]
	if run.State != "signed" || first.USD == nil || *first.USD != "1.500000" || first.At == nil || *first.At != f.clock.Load() || f.reads.Load() != 1 {
		t.Fatal("scheduled check-in did not update the local overview", run, first)
	}
	call = credentialRequest(t, New(f.Runner, ""))
	f.clock.Add(3600)
	finishRun(t, call, path)
	call("POST", fmt.Sprintf("/runs/%d/verify", run.ID), "", 200, nil)
	call("GET", "/overview", "", 200, nil)
	if b := balance(); b.At == nil || *b.At != *first.At || f.reads.Load() != 1 || f.posts.Load() != 1 {
		t.Fatal("revisiting a completed check-in refreshed the balance", b)
	}
	f.clock.Add(86400)
	f.already.Store(true)
	if r := schedule(); r.State != "already_signed" || f.reads.Load() != 1 {
		t.Fatal("pre-existing attendance queried the balance", r)
	}
	f.clock.Add(86400)
	f.denied.Store(true)
	if r := schedule(); r.State != "needs_action" || f.reads.Load() != 1 {
		t.Fatal("rejected check-in queried the balance", r)
	}
	f.denied.Store(false)
	f.already.Store(false)
	offline.Store(true)
	batch := finishRun(t, call, path)
	b := balance()
	if batch.NewlySigned != 1 || !b.Stale || b.Reason != "remote_unavailable" || b.USD == nil || *b.USD != *first.USD || b.At == nil || *b.At != *first.At {
		t.Fatal("failed balance read changed the check-in or lost the last reading", batch, b)
	}
	offline.Store(false)
	f.clock.Add(600)
	call("GET", "/overview", "", 200, nil)
	finishRun(t, call, path)
	if b := balance(); !b.Stale || f.reads.Load() != 2 || f.posts.Load() != 2 {
		t.Fatal("retried without a new success", b, f.reads.Load())
	}
	f.clock.Add(86400)
	schedule()
	if b := balance(); b.Stale || b.Reason != "" || b.At == nil || *b.At != f.clock.Load() || f.reads.Load() != 3 {
		t.Fatal("next success did not restore the balance", b)
	}
}

func TestLateBalanceCannotOverwriteNewerCheckin(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace credentials=%t", rotate), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var first atomic.Bool
			f := newBalanceFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if first.CompareAndSwap(false, true) {
					close(entered)
					<-release
					fmt.Fprint(w, `{"success":true,"data":{"quota":1}}`)
					return
				}
				fmt.Fprint(w, `{"success":true,"data":{"quota":1000000}}`)
			})
			defer once.Do(func() { close(release) })
			a := f.account
			done := make(chan error, 1)
			go func() { _, err := f.Execute(t.Context(), "", a.ID, false); done <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("check-in never reached the balance read")
			}
			version := a.Version
			if rotate {
				if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "second"}); err != nil {
					t.Fatal(err)
				}
				version++
			}
			f.clock.Add(86400)
			if batch, err := f.Execute(t.Context(), "", a.ID, false); err != nil || batch.NewlySigned != 1 {
				t.Fatal(batch, err)
			}
			once.Do(func() { close(release) })
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			var v overview
			credentialRequest(t, New(f.Runner, ""))("GET", "/overview", "", 200, &v)
			if b := v.Balances[a.ID]; b.Version != version || b.USD == nil || *b.USD != "2.000000" || f.reads.Load() != 2 {
				t.Fatal("late response overwrote the new balance", b)
			}
		})
	}
}
