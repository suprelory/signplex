package checkin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkinrule"
	"signplex/internal/customhttp"
	"signplex/internal/service"
	"signplex/internal/store"
)

func customConfig() customhttp.Config {
	return customhttp.Config{
		CredentialFields: []customhttp.CredentialField{{Name: "cookie", Required: true}},
		Headers:          map[string]string{"Cookie": "{{credentials.cookie}}"},
		Status: &customhttp.StatusConfig{Request: customhttp.Request{Path: "/state", Query: map[string]string{"date": "{{date}}"}},
			Success: &checkinrule.Rule{Field: "success", Value: json.RawMessage("true")}, Rule: checkinrule.StatusRule{Field: "data.checked"}, RewardField: "data.points"},
		Submit: customhttp.SubmitConfig{Request: customhttp.Request{Path: "/sign"}, Success: checkinrule.Rule{Field: "success", Value: json.RawMessage("true")}, RewardField: "data.reward"},
		Reward: customhttp.AmountFormat{Unit: "quota", QuotaPerUSD: "500000"},
	}
}

func customFixture(t *testing.T, handler http.HandlerFunc, config customhttp.Config) *fixture {
	t.Helper()
	f := setup(t, handler)
	s, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: new(customhttp.Kind), CustomHTTP: &config})
	if err != nil {
		t.Fatal(err)
	}
	f.site = s
	return f
}

func (f *fixture) customAccount(t *testing.T, name, cookie string) service.Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, name, "", 0, "", service.AccountTokens{CustomCredentials: map[string]string{"cookie": cookie}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCustomHTTPBatchStatusIsolationRewardAndBalance(t *testing.T) {
	var posts, reads, balances atomic.Int32
	c := customConfig()
	c.Balance = &customhttp.BalanceConfig{Request: customhttp.Request{Path: "/balance"}, Success: c.Submit.Success, Field: "data.balance", AmountFormat: customhttp.AmountFormat{Unit: "quota", QuotaPerUSD: "500000"}}
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Custom-Test" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect custom headers")
		}
		cookie := r.Header.Get("Cookie")
		switch r.Method + " " + r.URL.Path {
		case "GET /prefix/state":
			reads.Add(1)
			if r.URL.Query().Get("date") != today {
				t.Error("incorrect query date")
			}
			switch cookie {
			case "sid=first":
				fmt.Fprintf(w, `{"success":true,"data":{"checked":%t,"points":1000000}}`, posts.Load() != 0)
			case "sid=second":
				io.WriteString(w, `{"success":true,"data":{"checked":true,"points":0}}`)
			case "sid=unmapped":
				io.WriteString(w, `{"success":true,"data":{"checked":"false"}}`)
			default:
				t.Error("account credentials mixed")
			}
		case "POST /prefix/sign":
			if cookie != "sid=first" || reads.Load() == 0 {
				t.Error("wrong account submission")
			}
			posts.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "untrusted-rotation"})
			io.WriteString(w, `{"success":true,"data":{"reward":250000}}`)
		case "GET /prefix/balance":
			if cookie != "sid=first" || posts.Load() != 1 {
				t.Error("balance queried without success or cookie was rotated")
			}
			balances.Add(1)
			io.WriteString(w, `{"success":true,"data":{"balance":3750000}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}, c)
	if _, err := f.SetUserAgent(t.Context(), "Custom-Test"); err != nil {
		t.Fatal(err)
	}
	a := f.customAccount(t, "one", "sid=first")
	f.customAccount(t, "two", "sid=second")
	f.customAccount(t, "three", "sid=unmapped")
	if test, err := f.TestAccount(t.Context(), a.ID); err != nil || test.Status != "ready" || posts.Load() != 0 || balances.Load() != 0 {
		t.Fatal(test, err)
	}
	batch, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || batch.Completed != 2 || batch.NewlySigned != 1 || batch.NewRewardUSD == nil || *batch.NewRewardUSD != "0.5" || reads.Load() != 4 || posts.Load() != 1 || balances.Load() != 1 {
		t.Fatal(batch, err, reads.Load(), posts.Load(), balances.Load())
	}
	for _, r := range batch.Accounts {
		switch r.AccountName {
		case "one":
			if r.State != "signed" || r.RewardValue == nil || *r.RewardValue != "0.5" || r.RewardSource != "custom_usd" {
				t.Fatal(r)
			}
			history, err := f.History(t.Context(), "", "", "", r.ID)
			if err != nil || len(history[0].Attempts) != 2 || history[0].Attempts[1].Method != "POST" || history[0].Attempts[1].Endpoint != "/sign" {
				t.Fatal(history, err)
			}
			raw, _ := json.Marshal(history)
			if strings.Contains(string(raw), "sid=") || strings.Contains(string(raw), "?date=") {
				t.Fatal("history disclosed rendered request")
			}
		case "two":
			if r.State != "already_signed" || r.RewardValue == nil || *r.RewardValue != "0" {
				t.Fatal(r)
			}
		case "three":
			if r.State != "failed" || r.Reason != "status_mapping" || r.NextTry != nil {
				t.Fatal(r)
			}
		}
	}
	b, err := service.CachedBalance(t.Context(), f.DB, a)
	if err != nil || b.USD == nil || *b.USD != "7.5" || b.RateSource != "custom" {
		t.Fatal(b, err)
	}
	if again := runOne(t, f.Runner, a); again.NewlySigned || reads.Load() != 4 || balances.Load() != 1 {
		t.Fatal(again)
	}
}

func TestCustomHTTPReceiptRequiresExplicitSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, body, state string
		code              int
	}{
		{"accepted", `{"success":true,"data":{"reward":250000}}`, "signed", 200},
		{"duplicate", `{"code":"duplicate"}`, "already_signed", 409},
		{"conflict", `{"success":true,"code":"duplicate"}`, "failed", 200},
		{"http only", `{}`, "failed", 200},
		{"wrong type", `{"success":"true","data":{"reward":250000}}`, "failed", 200},
		{"html", `<html>not a receipt</html>`, "failed", 200},
		{"server error", `{"success":true}`, "failed", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sends atomic.Int32
			c := customConfig()
			c.Status = nil
			c.Submit.Request.Method = "GET"
			c.Submit.Duplicate = &checkinrule.Rule{Field: "code", Value: json.RawMessage(`"duplicate"`)}
			f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/prefix/sign" {
					t.Error("unexpected request")
				}
				sends.Add(1)
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}, c)
			a := f.customAccount(t, "A", "sid=secret")
			test, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || test.Status != "custom_config_valid" || test.HasStatusQuery == nil || *test.HasStatusQuery || sends.Load() != 0 {
				t.Fatal(test, err)
			}
			r := runOne(t, f.Runner, a)
			if r.State != tc.state || !r.ReceiptOnly || sends.Load() != 1 {
				t.Fatal(r)
			}
			if r.State == "failed" {
				var reward *string
				if err := f.DB.QueryRow("SELECT reward_value FROM runs WHERE id=?", r.ID).Scan(&reward); err != nil || reward != nil {
					t.Fatal("untrusted reward persisted", reward, err)
				}
			}
			if _, err := f.Verify(t.Context(), r.ID); err != nil || sends.Load() != 1 {
				t.Fatal("inspection sent a request", err)
			}
			again := runOne(t, f.Runner, a)
			want := int32(1)
			if !r.Complete() {
				want = 2
			}
			if sends.Load() != want || again.ID != r.ID {
				t.Fatal("manual retry did not reuse the daily task", again, sends.Load())
			}
			history, err := f.History(t.Context(), "", "", "", r.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, attempt := range history[0].Attempts {
				if attempt.Step == "submit" && attempt.Method != "GET" {
					t.Fatal("wrong history method", attempt)
				}
			}
		})
	}
}

func TestCustomHTTPAmbiguousGETSubmissionRetriesAndChecksStatus(t *testing.T) {
	for _, query := range []bool{true, false} {
		t.Run(fmt.Sprint(query), func(t *testing.T) {
			var sends atomic.Int32
			c := customConfig()
			c.Submit.Request.Method = "GET"
			c.Submit.Duplicate = &checkinrule.Rule{Field: "code", Value: json.RawMessage(`"duplicate"`)}
			if !query {
				c.Status = nil
			}
			f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/prefix/state" {
					fmt.Fprintf(w, `{"success":true,"data":{"checked":%t}}`, sends.Load() > 0)
					return
				}
				if sends.Add(1) == 1 {
					abortResponse(w)
				} else {
					w.WriteHeader(409)
					io.WriteString(w, `{"code":"duplicate"}`)
				}
			}, c)
			a := f.customAccount(t, "A", "sid=secret")
			r := runOne(t, f.Runner, a)
			if r.State != "failed" || r.NextTry == nil || sends.Load() != 1 {
				t.Fatal(r, sends.Load())
			}
			f.clock.Store(*r.NextTry)
			batch, err := f.Execute(t.Context(), "", "", true)
			want := int32(2)
			if query {
				want = 1
			}
			if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].State != "already_signed" || sends.Load() != want {
				t.Fatal(batch, err, sends.Load())
			}
			for range 3 {
				runOne(t, f.Runner, a)
				f.Verify(t.Context(), r.ID)
			}
			if sends.Load() != want {
				t.Fatal("completed task was submitted again")
			}
		})
	}
}

func TestCustomHTTPRecheckAfterCorrectingStatusValues(t *testing.T) {
	for _, action := range []string{"check in", "verify", "scheduled"} {
		t.Run(action, func(t *testing.T) {
			var reads, submits atomic.Int32
			c := customConfig()
			c.Status.Request = customhttp.Request{Path: "/api/checkin/status"}
			c.Status.Success = nil
			c.Status.Rule = checkinrule.StatusRule{Field: "can_spin", Signed: json.RawMessage("true"), Unsigned: json.RawMessage("false")}
			c.Submit.Request.Path = "/api/checkin/spin"
			f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /prefix/api/checkin/status":
					reads.Add(1)
					io.WriteString(w, `{"can_spin":false}`)
				case "POST /prefix/api/checkin/spin":
					submits.Add(1)
					abortResponse(w)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}, c)
			a := f.customAccount(t, "Inkpixel", "sid=test")
			run := runOne(t, f.Runner, a)
			if run.State != "failed" || run.Reason != "network" || run.NextTry == nil || reads.Load() != 1 || submits.Load() != 1 {
				t.Fatal(run, reads.Load(), submits.Load())
			}

			if action == "verify" {
				again, err := f.Verify(t.Context(), run.ID)
				if err != nil || again.NextTry == nil || *again.NextTry != *run.NextTry || again.retries != run.retries || again.State != "failed" || again.Reason != "network" || reads.Load() != 2 {
					t.Fatal("early unsigned read consumed the scheduled retry", again, err)
				}
			}
			c.Status.Rule.Signed, c.Status.Rule.Unsigned = c.Status.Rule.Unsigned, c.Status.Rule.Signed
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{CustomHTTP: &c}); err != nil {
				t.Fatal(err)
			}
			test, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || test.Status != "already_signed" || string(test.Value) != "false" || test.Day != run.Day {
				t.Fatal(test, err)
			}
			before := reads.Load()
			switch action {
			case "verify":
				run, err = f.Verify(t.Context(), run.ID)
			case "scheduled":
				f.clock.Store(*run.NextTry)
				batch, err := f.Execute(t.Context(), "", "", true)
				if err != nil || len(batch.Accounts) != 1 {
					t.Fatal(batch, err)
				}
				run = batch.Accounts[0]
			default:
				run = runOne(t, f.Runner, a)
			}
			if err != nil || run.State != "already_signed" || run.NewlySigned || run.RemoteDay != test.Day || run.NextTry != nil || reads.Load() != before+1 || submits.Load() != 1 {
				t.Fatal(run, err, reads.Load(), submits.Load())
			}
		})
	}
}

func TestCustomHTTPRetryUsesCurrentConfigurationAfterRestart(t *testing.T) {
	var sends atomic.Int32
	c := customConfig()
	c.Balance = &customhttp.BalanceConfig{Request: customhttp.Request{Path: "/balance"}, Success: c.Submit.Success, Field: "balance", AmountFormat: customhttp.AmountFormat{Unit: "usd"}}
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/state":
			io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
		case "/prefix/sign":
			sends.Add(1)
			w.WriteHeader(503)
			io.WriteString(w, `{"data":{"reward":500000}}`)
		case "/prefix/new-state":
			io.WriteString(w, `{"success":true,"data":{"checked":true}}`)
		case "/prefix/new-sign":
			sends.Add(1)
			io.WriteString(w, `{"success":true,"data":{"reward":250000}}`)
		default:
			t.Error("unexpected endpoint or stale balance template used")
			w.WriteHeader(404)
		}
	}, c)
	a := f.customAccount(t, "A", "sid=secret")
	r := runOne(t, f.Runner, a)
	if r.State != "failed" || r.NextTry == nil {
		t.Fatal(r)
	}
	c.Status.Request.Path = "/new-state"
	c.Status.Rule.Signed, c.Status.Rule.Unsigned = json.RawMessage("false"), json.RawMessage("true")
	c.Submit.Request.Path = "/new-sign"
	c.Balance = nil
	if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{CustomHTTP: &c}); err != nil {
		t.Fatal(err)
	}
	f.DB.Close()
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	db.Now = f.Now
	f.Runner.Config.Store = db
	f.clock.Store(*r.NextTry)
	batch, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 {
		t.Fatal(batch, err)
	}
	r = batch.Accounts[0]
	if r.State != "signed" || r.RewardValue == nil || *r.RewardValue != "0.5" || sends.Load() != 2 || r.ExecutionCount != 2 {
		t.Fatal(r)
	}
	history, err := f.History(t.Context(), "", "", "", r.ID)
	if err != nil || len(history[0].Attempts) != 4 {
		t.Fatal(history, err)
	}
	for i, a := range history[0].Attempts {
		if a.ExecutionNo != i/2+1 || a.ConfigRevision == nil || *a.ConfigRevision != i/2+1 {
			t.Fatal("lost execution/configuration history", a)
		}
	}
}

func TestCustomHTTPRetryUsesChangedCredentials(t *testing.T) {
	var requests atomic.Int32
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == "POST" {
			if r.Header.Get("Cookie") == "sid=old" {
				abortResponse(w)
			} else if r.Header.Get("Cookie") == "sid=new" {
				io.WriteString(w, `{"success":true}`)
			} else {
				t.Error("unexpected credentials")
			}
			return
		}
		io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
	}, customConfig())
	a := f.customAccount(t, "A", "sid=old")
	r := runOne(t, f.Runner, a)
	if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{CustomCredentials: map[string]string{"cookie": "sid=new"}}); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(120)
	count := requests.Load()
	r, err := f.Retry(t.Context(), r.ID)
	if err != nil || r.State != "signed" || requests.Load() != count+2 {
		t.Fatal(r, err)
	}
}

func TestCustomHTTPMidnightAndConfigurationFences(t *testing.T) {
	for _, mode := range []string{"before submit", "during submit", "config change", "credential change"} {
		t.Run(mode, func(t *testing.T) {
			var f *fixture
			var a service.Account
			var sends atomic.Int32
			c := customConfig()
			if mode == "during submit" {
				c.Status = nil
			}
			f = customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					sends.Add(1)
					if mode == "during submit" {
						f.clock.Add(20)
					}
					io.WriteString(w, `{"success":true}`)
					return
				}
				switch mode {
				case "before submit":
					f.clock.Add(20)
				case "config change":
					changed := customConfig()
					changed.Submit.Request.Path = "/new-sign"
					if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{CustomHTTP: &changed}); err != nil {
						t.Error(err)
					}
				case "credential change":
					if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{CustomCredentials: map[string]string{"cookie": "sid=new"}}); err != nil {
						t.Error(err)
					}
				}
				io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
			}, c)
			f.clock.Store(time.Date(2026, 11, 27, 23, 59, 50, 0, time.UTC).Unix())
			a = f.customAccount(t, "A", "sid=old")
			r := runOne(t, f.Runner, a)
			if r.Complete() {
				t.Fatal("invalid success", r)
			}
			if mode == "during submit" {
				if sends.Load() != 1 || r.State != "failed" || r.Reason != "date_mismatch" || r.NextTry != nil {
					t.Fatal(r)
				}
			} else if sends.Load() != 0 {
				t.Fatal("fence allowed submit", r)
			}
		})
	}
}

func TestCustomHTTPTurnstileLocationsAndReadOnlyTest(t *testing.T) {
	for _, location := range []string{"query", "form", "json"} {
		t.Run(location, func(t *testing.T) {
			var sends, reads atomic.Int32
			c := customConfig()
			c.Turnstile = &customhttp.TurnstileConfig{SiteKey: "site-key", PagePath: "/console", TokenLocation: location, TokenField: "cf-token", Action: "sign"}
			if location == "form" {
				c.Submit.Request.BodyType = "form"
				c.Submit.Request.Form = map[string]string{"cookie": "{{credentials.cookie}}"}
			}
			if location == "json" {
				c.Submit.Request.BodyType = "json"
				c.Submit.Request.JSON = json.RawMessage(`{"cookie":"{{credentials.cookie}}","id":9007199254740993}`)
			}
			f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					reads.Add(1)
					if r.URL.Query().Get("cf-token") != "" {
						t.Error("token leaked to status")
					}
					fmt.Fprintf(w, `{"success":true,"data":{"checked":%t}}`, sends.Load() > 0)
					return
				}
				sends.Add(1)
				var token string
				switch location {
				case "query":
					token = r.URL.Query().Get("cf-token")
				case "form":
					r.ParseForm()
					token = r.PostForm.Get("cf-token")
					if r.PostForm.Get("cookie") != "sid=secret" {
						t.Error("lost form credential")
					}
				case "json":
					var body map[string]json.RawMessage
					json.NewDecoder(r.Body).Decode(&body)
					json.Unmarshal(body["cf-token"], &token)
					if string(body["id"]) != "9007199254740993" || string(body["cookie"]) != `"sid=secret"` {
						t.Error("JSON fields changed during token injection")
					}
				}
				if token != "verification-secret-token" || r.UserAgent() != "solved-UA" {
					t.Error("missing solved token/UA")
				}
				io.WriteString(w, `{"success":true,"data":{"reward":"verification-secret-token"}}`)
			}, c)
			creates := installVerification(t, f, false, nil)
			a := f.customAccount(t, "A", "sid=secret")
			if test, err := f.TestAccount(t.Context(), a.ID); err != nil || test.Status != "ready" || creates.Load() != 0 {
				t.Fatal(test, err)
			}
			r := runOne(t, f.Runner, a)
			if r.State != "signed" || sends.Load() != 1 || creates.Load() != 1 || reads.Load() != 3 || r.RewardValue != nil {
				t.Fatal(r, sends.Load(), creates.Load(), reads.Load())
			}
			b := f.customAccount(t, "B", "sid=another")
			if r := runOne(t, f.Runner, b); r.State != "already_signed" || creates.Load() != 1 {
				t.Fatal(r)
			}
		})
	}
}

func TestCustomHTTPRawRewardsDoNotInvalidateUSDSummary(t *testing.T) {
	c := customConfig()
	c.Status = nil
	c.Reward.Unit, c.Reward.QuotaPerUSD = "raw", ""
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"success":true}`) }, c)
	a := f.customAccount(t, "A", "sid=raw")
	r := runOne(t, f.Runner, a)
	b := summarize([]Run{r, {NewlySigned: true, State: "signed", SiteKind: "new-api", RewardSource: quotaUSD, RewardValue: new("0.25")}})
	if r.State != "signed" || r.RewardSource != "custom_raw" || b.NewRewardUSD == nil || *b.NewRewardUSD != "0.25" {
		t.Fatal(r, b)
	}
}

func TestCustomHTTPInterruptedSubmissionRestartsFullFlow(t *testing.T) {
	var submits atomic.Int32
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/state" {
			submits.Add(1)
		}
		io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
	}, customConfig())
	a := f.customAccount(t, "A", "sid=secret")
	items, err := f.manual(t.Context(), "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.claim(t.Context(), items[0].id, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if blocked, err := f.beginSubmitAt(t.Context(), &j, 200, "/sign"); err != nil || blocked.state != "" {
		t.Fatal(blocked, err)
	}
	f.clock.Add(int64((2 * time.Minute) / time.Second))
	batch, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].State != "failed" || batch.Accounts[0].Reason != "interrupted" || batch.Accounts[0].NextTry == nil || submits.Load() != 0 {
		t.Fatal("interruption was not recorded before retry", batch, err)
	}
	f.clock.Store(*batch.Accounts[0].NextTry)
	batch, err = f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].State != "signed" || submits.Load() != 1 {
		t.Fatal("interrupted submission did not retry", batch, err)
	}
}

func TestCustomHTTPInheritsProxyAndAllowsAccountOverride(t *testing.T) {
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("request bypassed proxy"); w.WriteHeader(500) }, customConfig())
	for i, mode := range []string{"inherited", "override"} {
		var requests, submits atomic.Int32
		cookie := "sid=" + mode
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if !r.URL.IsAbs() || r.Header.Get("Cookie") != cookie {
				t.Error("wrong proxy request")
			}
			if r.Method == "POST" {
				submits.Add(1)
				io.WriteString(w, `{"success":true}`)
				return
			}
			fmt.Fprintf(w, `{"success":true,"data":{"checked":%t}}`, submits.Load() > 0)
		}))
		t.Cleanup(proxy.Close)
		p, err := f.SaveProxy(t.Context(), "", service.ProxyInput{Name: mode, URL: new(proxy.URL)})
		if err != nil {
			t.Fatal(err)
		}
		accountProxy := ""
		if i == 0 {
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{ProxyID: &p.ID}); err != nil {
				t.Fatal(err)
			}
		} else {
			accountProxy = p.ID
		}
		a, err := f.CreateAccount(t.Context(), f.site.ID, mode, "", 0, accountProxy, service.AccountTokens{CustomCredentials: map[string]string{"cookie": cookie}})
		if err != nil {
			t.Fatal(err)
		}
		if r := runOne(t, f.Runner, a); r.State != "signed" || requests.Load() != 2 || submits.Load() != 1 {
			t.Fatal(r, requests.Load(), submits.Load())
		}
	}
}

func TestCustomHTTPTurnstileRejectionAllowsExplicitRetry(t *testing.T) {
	c := customConfig()
	c.Turnstile = &customhttp.TurnstileConfig{SiteKey: "site-key", TokenLocation: "query", TokenField: "token"}
	var sends atomic.Int32
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
			return
		}
		sends.Add(1)
		io.WriteString(w, `{"success":false,"message":"Turnstile verification failed"}`)
	}, c)
	a := f.customAccount(t, "A", "sid=secret")
	if r := runOne(t, f.Runner, a); r.State != "failed" || r.NextTry != nil || sends.Load() != 0 {
		t.Fatal("submitted without a configured solver", r)
	}
	creates := installVerification(t, f, false, nil)
	r := runOne(t, f.Runner, a)
	if r.State != "failed" || r.NextTry != nil || r.Challenge != "turnstile" || sends.Load() != 1 || creates.Load() != 1 {
		t.Fatal(r)
	}
	if _, err := f.Verify(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 1 || creates.Load() != 1 {
		t.Fatal("read-only inspection retried a submission")
	}
	runOne(t, f.Runner, a)
	if sends.Load() != 2 || creates.Load() != 2 {
		t.Fatal("explicit retry failed to acquire a new token and submit")
	}
}
