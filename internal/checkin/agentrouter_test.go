package checkin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/agentrouter"
	"signplex/internal/outbound"
	"signplex/internal/service"
	"signplex/internal/store"
)

func agentFixture(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	f := setup(t, handler)
	kind := agentrouter.Kind
	var err error
	f.site, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: &kind})
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *fixture) agentAccount(t *testing.T, username string) service.Account {
	t.Helper()
	password := "  密码 🦊  "
	a, err := f.CreateAccount(t.Context(), f.site.ID, username, "", 0, "", service.AccountTokens{Username: &username, Password: &password})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAgentRouterStrictReceiptAndNoRepeatedLogin(t *testing.T) {
	for _, tc := range []struct {
		name, body, state, reason string
		status                    int
	}{
		{"receipt without ID or session", `{"success":true,"data":{"checked_in":true}}`, "confirmed", "login_receipt", 200},
		{"login only", `{"success":true,"data":{"id":42}}`, "unknown", "checked_in_missing", 200},
		{"not checked", `{"success":true,"data":{"checked_in":false}}`, "unknown", "checked_in_false", 200},
		{"string flag", `{"success":true,"data":{"checked_in":"true"}}`, "unknown", "checked_in_invalid", 200},
		{"null flag", `{"success":true,"data":{"checked_in":null}}`, "unknown", "checked_in_invalid", 200},
		{"string success", `{"success":"true","data":{"checked_in":true}}`, "unknown", "business_error", 200},
		{"non object", `{"success":true,"data":[]}`, "unknown", "invalid_response", 200},
		{"explicit rejection", `{"success":false,"message":"invalid password","data":{"checked_in":true}}`, "needs_action", "password_rejected", 200},
		{"401 alone", `{"success":true,"data":{"checked_in":true}}`, "unknown", "http_error", 401},
		{"403 alone", `{"success":true,"data":{"checked_in":true}}`, "unknown", "forbidden", 403},
		{"server error", `{"success":false,"message":"invalid password"}`, "unknown", "remote_unavailable", 503},
		{"rate limited", `{"success":true,"data":{"checked_in":true}}`, "unknown", "rate_limit", 429},
		{"interaction", `{"success":true,"data":{"require_2fa":true,"checked_in":true}}`, "unknown", "interaction_required", 200},
		{"turnstile", `{"success":false,"message_key":"Turnstile verification failed, please refresh and try again!"}`, "unknown", "interaction_required", 403},
		{"invalid JSON", `{"success":true,"data":{"checked_in":true}} {}`, "unknown", "invalid_response", 200},
		{"redirect", "", "unknown", "redirect", 307},
		{"HTML", "<html>login</html>", "unknown", "invalid_response", 200},
		{"connection lost", "", "unknown", "network", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/prefix"+agentrouter.LoginPath {
					t.Error("unexpected endpoint")
					return
				}
				posts.Add(1)
				if tc.status == 0 {
					abortResponse(w)
					return
				}
				if tc.status == 429 {
					w.Header().Set("Retry-After", "600")
				}
				if tc.status == 307 {
					w.Header().Set("Location", "/elsewhere")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			a := f.agentAccount(t, "member")
			run := runOne(t, f.Runner, a)
			if run.State != tc.state || run.Reason != tc.reason || run.NewlySigned || run.Reward != nil || run.RewardValue != nil || (run.version == nil) != (tc.state == "needs_action") {
				t.Fatalf("%+v", run)
			}
			if tc.status == 429 && (run.NextTry == nil || *run.NextTry != f.Now().Unix()+600) {
				t.Fatal("Retry-After lost")
			}
			if (run.Challenge == "turnstile") != (tc.name == "turnstile") {
				t.Fatal("incorrect challenge type", run.Challenge)
			}
			runOne(t, f.Runner, a)
			if _, err := f.Verify(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
			if posts.Load() != 1 {
				t.Fatal("repeated login", posts.Load())
			}
		})
	}
}

func TestAgentRouterMultiAccountSessionsAndDailyLogin(t *testing.T) {
	const password = "  密码 🦊  "
	var posts atomic.Int32
	var f *fixture
	dayTwo := atomic.Bool{}
	f = agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/prefix")
		if r.UserAgent() != "Agent-Test" {
			t.Error("global UA missing")
		}
		if path == agentrouter.LoginPath {
			posts.Add(1)
			var c agentrouter.Credentials
			if err := json.NewDecoder(r.Body).Decode(&c); err != nil || c.Password != password || (c.Username != "Alpha" && c.Username != "Beta@Example.org") || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("New-API-User") != "" || r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/prefix/login" {
				t.Error("bad login envelope")
			}
			if c.Username == "Alpha" {
				w.Header().Add("Set-Cookie", "session=one; Path=/prefix; HttpOnly")
				fmt.Fprint(w, `{"success":true,"data":{"id":"9007199254740993","checked_in":true,"access_token":"do-not-send"}}`)
			} else {
				w.Header().Add("Set-Cookie", "theme=dark; Path=/prefix")
				fmt.Fprint(w, `{"success":true,"data":{"id":2,"checked_in":false,"token":"two"}}`)
			}
			return
		}
		if r.Method != "GET" {
			t.Errorf("unexpected write to %s", path)
			return
		}
		id := r.Header.Get("New-API-User")
		if path == "/api/status" {
			if id != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Error("authenticated public request")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":1000000}}`)
			return
		}
		if id == "9007199254740993" {
			c, err := r.Cookie("session")
			if err != nil || (c.Value != "one" && c.Value != "rotated") || r.Header.Get("Authorization") != "" {
				t.Error("Cookie session crossed accounts")
			}
			w.Header().Add("Set-Cookie", "session=rotated; Path=/prefix")
		} else if id != "2" || r.Header.Get("Authorization") != "Bearer two" || r.Header.Get("Cookie") != "" {
			t.Error("Bearer session crossed accounts")
		}
		switch path {
		case agentrouter.ProfilePath:
			fmt.Fprintf(w, `{"success":true,"data":{"id":%q,"quota":750000,"today_income":750000}}`, id)
		case agentrouter.LogPath:
			if id == "9007199254740993" && !dayTwo.Load() {
				var stored, ack int
				if err := f.DB.QueryRow("SELECT count(*),COALESCE(MAX(submit_ack),0) FROM runs WHERE state='confirmed'").Scan(&stored, &ack); err != nil || stored < 1 || ack != 1 {
					t.Error("GET preceded receipt commit", err)
				}
			}
			stamp := f.Now().Unix()
			if id == "9007199254740993" || dayTwo.Load() {
				stamp--
			}
			fmt.Fprintf(w, `{"success":true,"data":[{"type":"4","content":"每日签到成功，增加额度 ＄25.000000 额度。","created_at":%d,"user_id":%q}]}`, stamp, id)
		default:
			t.Errorf("unexpected path %s", path)
		}
	})
	if _, err := f.SetUserAgent(t.Context(), "Agent-Test"); err != nil {
		t.Fatal(err)
	}
	a := f.agentAccount(t, " Alpha ")
	b := f.agentAccount(t, "Beta@Example.org")
	check, err := f.TestAccount(t.Context(), a.ID)
	if err != nil || check.Status != "session_missing" || posts.Load() != 0 {
		t.Fatal(check, err)
	}
	batch, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || batch.Total != 2 || batch.Completed != 2 || batch.NewlySigned != 0 || batch.NewQuota != 0 || posts.Load() != 2 {
		t.Fatal(batch, err)
	}
	for _, run := range batch.Accounts {
		if run.Reward != nil || run.RewardValue == nil || *run.RewardValue != "25.000000" || run.RewardSource != "log_usd" || (run.AccountID == a.ID && run.State != "already_signed") || (run.AccountID == b.ID && run.State != "confirmed") {
			t.Fatal(run)
		}
		history, err := f.History(t.Context(), "", "", "", run.ID)
		if err != nil || len(history) != 1 || history[0].RewardValue == nil || *history[0].RewardValue != "25.000000" || history[0].RewardSource != "log_usd" {
			t.Fatal("log reward was not persisted", history, err)
		}
	}
	replay, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || posts.Load() != 2 || replay.NewlySigned != 0 || replay.NewRewardUSD == nil || *replay.NewRewardUSD != "0" {
		t.Fatal("replayed or counted a confirmed log reward as newly earned", replay, err)
	}
	balances, err := service.BalanceSnapshots(t.Context(), f.DB)
	bal := balances[b.ID]
	if err != nil || len(balances) != 1 || bal.USD == nil || *bal.USD != "0.750000" || bal.RateSource != "site" {
		t.Fatal("only the newly confirmed login should update its balance", balances, err)
	}
	// Moving the site keeps both accounts and today's receipts, but neither the cookie nor the bearer.
	if _, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{URL: new(f.site.BaseURL + "/moved"), AllowHTTP: true}); err != nil {
		t.Fatal(err)
	}
	if check, err := f.testAccount(t.Context(), f.site, a); err != nil || check.Status != "config_changed" {
		t.Fatal("old address could still acquire a session", check, err)
	}
	for _, account := range []service.Account{a, b} {
		stored, err := service.AccountInSite(t.Context(), f.DB, f.site.ID, account.ID)
		if err != nil || stored.VerifiedUserID == 0 || stored.Version != account.Version || stored.NextDue == nil || *stored.NextDue != *account.NextDue {
			t.Fatal("address change lost account identity or schedule", err)
		}
		if check, err := f.TestAccount(t.Context(), account.ID); err != nil || check.Status != "session_unavailable_after_login" {
			t.Fatal("old session survived the move", check, err)
		}
		if !runOne(t, f.Runner, account).Complete() || posts.Load() != 2 {
			t.Fatal("address change replayed a completed login")
		}
	}
	if _, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{URL: &f.site.BaseURL, AllowHTTP: true}); err != nil {
		t.Fatal(err)
	}
	dayTwo.Store(true)
	f.clock.Add(86400)
	batch, err = f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || batch.Completed != 2 || posts.Load() != 4 {
		t.Fatal(batch, err)
	}
	for _, run := range batch.Accounts {
		if run.State != "already_signed" || run.RewardValue == nil || *run.RewardValue != "25.000000" || run.RewardSource != "log_usd" {
			t.Fatal(run)
		}
	}
}

func TestAgentRouterLateLoginCannotOverwriteRotation(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || posts.Add(1) != 1 {
			t.Error("repeated login")
			return
		}
		close(arrived)
		<-release
		w.Header().Add("Set-Cookie", "session=late; Path=/")
		fmt.Fprint(w, `{"success":true,"data":{"id":42,"checked_in":true}}`)
	})
	a := f.agentAccount(t, "member")
	done := make(chan error, 1)
	go func() { _, err := f.Execute(t.Context(), "", a.ID, false); done <- err }()
	<-arrived
	password := "changed"
	err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Password: &password})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	run := runOne(t, f.Runner, a)
	if run.State != "unknown" || run.accepted || run.version == nil || *run.version != 1 || posts.Load() != 1 {
		t.Fatal(run)
	}
	var box []byte
	var id, last *int64
	if err := f.DB.QueryRow("SELECT session_box,verified_user_id,last_login_at FROM agentrouter_sessions WHERE account_id=?", a.ID).Scan(&box, &id, &last); err != nil || len(box) > 0 || id != nil || last != nil {
		t.Fatal("late session stored", err)
	}
}

func TestAgentRouterInterruptedBoundaryAndHistoricalVerification(t *testing.T) {
	var posts, logs atomic.Int32
	var target int64
	var dayTwo atomic.Bool
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			w.Header().Add("Set-Cookie", "session=a; Path=/")
			fmt.Fprint(w, `{"success":true,"data":{"id":8,"checked_in":true}}`)
		case "/prefix" + agentrouter.LogPath:
			logs.Add(1)
			if dayTwo.Load() {
				if r.URL.Query().Get("end_timestamp") != fmt.Sprint(target+16*3600-1) {
					t.Error("queried current day instead of target day")
				}
				fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"created_at":%d,"content":"daily check-in success"}]}`, target)
			} else {
				fmt.Fprint(w, `{"success":true,"items":[]}`)
			}
		case "/prefix" + agentrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":8}}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	a := f.agentAccount(t, "member")
	if !runOne(t, f.Runner, a).Complete() {
		t.Fatal("failed to establish session")
	}
	f.clock.Add(86400)
	target = f.clock.Load()
	items, err := f.manual(t.Context(), "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.claim(t.Context(), items[0].id, "manual")
	if err != nil {
		t.Fatal(err)
	}
	s, failure := f.OpenAgentSession(t.Context(), j.site, j.account, outbound.Route{})
	if failure != nil {
		t.Fatal(failure)
	}
	j.agent = s
	blocked, err := f.beginSubmitAt(t.Context(), &j, 0, agentrouter.LoginPath)
	if err != nil || blocked.state != "" {
		t.Fatal(blocked, err)
	}
	// Simulate termination after the durable boundary, with both leases still held.
	dayTwo.Store(true)
	f.clock.Add(86400)
	reopened, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.Now = f.Now
	restarted := f.Runner
	restarted.Config = service.Config{Store: reopened}
	r, err := restarted.Verify(t.Context(), j.ID)
	if err != nil || r.State != "confirmed" || r.RemoteDay != j.Day || posts.Load() != 1 || logs.Load() < 2 {
		t.Fatal(r, err)
	}
}

func TestAgentRouterCrossMidnightReceiptUsesDatedLogs(t *testing.T) {
	var f *fixture
	var posts atomic.Int32
	f = agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			f.clock.Add(2)
			w.Header().Add("Set-Cookie", "session=one; Path=/")
			fmt.Fprint(w, `{"success":true,"data":{"id":1,"checked_in":true}}`)
		case "/prefix" + agentrouter.LogPath:
			fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"created_at":%d,"content":"签到成功"}]}`, f.Now().Unix())
		default:
			t.Error("unexpected endpoint")
		}
	})
	at := time.Date(2026, 11, 27, 23, 59, 59, 0, time.UTC).Unix()
	f.clock.Store(at)
	run := runOne(t, f.Runner, f.agentAccount(t, "member"))
	if run.State != "verifying" || run.NextTry == nil || *run.NextTry != at+2+60 || run.accepted || run.RemoteDay != "" || posts.Load() != 1 {
		t.Fatal(run)
	}
	for _, delay := range []int64{60, 300} {
		f.clock.Add(delay)
		var err error
		run, err = f.Verify(context.Background(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if run.State != "unknown" || posts.Load() != 1 {
		t.Fatal(run)
	}
}
