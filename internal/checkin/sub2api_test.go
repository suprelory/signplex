package checkin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/sub2api"
)

func forkFixture(t *testing.T, handler http.HandlerFunc, config sub2api.Config) *fixture {
	t.Helper()
	f := setup(t, handler)
	kind := sub2api.Kind
	site, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: &kind, Sub2API: &config})
	if err != nil {
		t.Fatal(err)
	}
	f.site = site
	return f
}

func (f *fixture) panelAccount(t *testing.T, name string, tokens service.AccountTokens) service.Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, name, "", 0, "", tokens)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestForkBatchChecksBeforeSubmittingAndKeepsRewards(t *testing.T) {
	var posts, reads, balances atomic.Int32
	c := sub2api.Config{StatusPath: "/ext/state?on={date}", SubmitPath: "/ext/claim", EmptyJSON: true,
		StatusRule: sub2api.StatusRule{Field: "data.checked"}, RewardField: "data.credits", StatusRewardField: "data.bonus"}
	f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Panel-Test" || r.Header.Get("New-Api-User") != "" {
			t.Error("incorrect panel headers")
		}
		auth := r.Header.Get("Authorization")
		switch r.Method + " " + r.URL.Path {
		case "GET /prefix/ext/state":
			reads.Add(1)
			if r.URL.Query().Get("on") != today {
				t.Error("wrong query date")
			}
			switch auth {
			case "Bearer first":
				fmt.Fprintf(w, `{"code":0,"data":{"checked":%t,"bonus":14}}`, posts.Load() > 0)
			case "Bearer second":
				io.WriteString(w, `{"code":0,"data":{"checked":true,"bonus":"7 积分"}}`)
			case "Bearer unmapped":
				io.WriteString(w, `{"code":0,"data":{"checked":"false"}}`)
			default:
				t.Error("unexpected account")
			}
		case "POST /prefix/ext/claim":
			if auth != "Bearer first" || reads.Load() == 0 {
				t.Error("unauthorized submission")
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != "{}" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("expected empty JSON")
			}
			posts.Add(1)
			io.WriteString(w, `{"code":0,"data":{"credits":0}}`)
		case "GET /prefix/api/v1/auth/me":
			if auth != "Bearer first" || posts.Load() != 1 {
				t.Error("profile was read for an account without a new success")
			}
			balances.Add(1)
			io.WriteString(w, `{"code":0,"data":{"id":1,"balance":-1.25}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}, c)
	if _, err := f.SetUserAgent(t.Context(), "Panel-Test"); err != nil {
		t.Fatal(err)
	}
	first := f.panelAccount(t, "one", service.AccountTokens{AuthToken: "first"})
	f.panelAccount(t, "two", service.AccountTokens{AuthToken: "second"})
	f.panelAccount(t, "three", service.AccountTokens{AuthToken: "unmapped"})
	if res, err := f.TestAccount(t.Context(), first.ID); err != nil || res.Status != "ready" || res.Field != "data.checked" || string(res.Value) != "false" || posts.Load() != 0 {
		t.Fatal(res, err)
	}
	batch, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || batch.Completed != 2 || batch.NewlySigned != 1 || batch.NewQuota != 0 || posts.Load() != 1 || reads.Load() != 5 {
		t.Fatalf("batch %+v reads %d posts %d err %v", batch, reads.Load(), posts.Load(), err)
	}
	for _, r := range batch.Accounts {
		switch r.AccountName {
		case "one":
			if r.State != "signed" || r.RewardValue == nil || *r.RewardValue != "0" || r.Reward != nil || r.RemoteDay != today {
				t.Fatal(r)
			}
		case "two":
			if r.State != "already_signed" || r.RewardValue == nil || *r.RewardValue != "7 积分" {
				t.Fatal(r)
			}
		case "three":
			if r.State != "needs_action" || r.Reason != "status_mapping" || r.RewardValue != nil {
				t.Fatal(r)
			}
		}
	}
	if again := runOne(t, f.Runner, first); again.NewlySigned || posts.Load() != 1 || reads.Load() != 5 || balances.Load() != 1 {
		t.Fatal(again)
	}
	b, err := service.CachedBalance(t.Context(), f.DB, first)
	if err != nil || b.USD == nil || *b.USD != "-1.25" || b.Quota != nil {
		t.Fatal(b, err)
	}
}

func TestForkAmbiguousAndDuplicateSubmissionsOnlyReadAgain(t *testing.T) {
	for _, mode := range []string{"lost", "duplicate", "401", "empty"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					fmt.Fprintf(w, `{"code":0,"data":{"checked":%t,"points":2.5}}`, posts.Load() > 0)
					return
				}
				posts.Add(1)
				switch mode {
				case "lost":
					abortResponse(w)
				case "duplicate":
					w.WriteHeader(409)
					io.WriteString(w, `{"status":"duplicate"}`)
				case "401":
					w.WriteHeader(401)
				case "empty":
					w.WriteHeader(204)
				}
			}, sub2api.Config{StatusPath: "/x", SubmitPath: "/x", StatusRule: sub2api.StatusRule{Field: "data.checked"}, StatusRewardField: "data.points", Duplicate: &sub2api.Rule{Field: "status", Value: json.RawMessage(`"duplicate"`)}})
			a := f.panelAccount(t, "A", service.AccountTokens{AuthToken: "account"})
			r := runOne(t, f.Runner, a)
			want := "confirmed"
			if mode == "duplicate" {
				want = "already_signed"
			}
			if r.State != want || r.RewardValue == nil || *r.RewardValue != "2.5" || posts.Load() != 1 {
				t.Fatal(r, posts.Load())
			}
			runOne(t, f.Runner, a)
			if posts.Load() != 1 {
				t.Fatal("replayed POST")
			}
		})
	}
}

func TestForkVerificationSnapshotSurvivesRestartAndRuleEdit(t *testing.T) {
	var posts atomic.Int32
	var visible atomic.Bool
	c := sub2api.Config{StatusPath: "/old", SubmitPath: "/post", StatusRule: sub2api.StatusRule{Field: "data.ok"}, RewardField: "data.reward"}
	f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /prefix/old":
			fmt.Fprintf(w, `{"code":0,"data":{"ok":%t}}`, visible.Load())
		case "POST /prefix/post":
			posts.Add(1)
			io.WriteString(w, `{"code":0,"data":{"reward":"12 points"}}`)
		case "GET /prefix/api/v1/auth/me":
			if !visible.Load() {
				t.Error("balance requested before confirmation")
			}
			io.WriteString(w, `{"code":0,"data":{"id":1,"balance":3}}`)
		default:
			t.Error("original verification rules were lost")
			w.WriteHeader(404)
		}
	}, c)
	a := f.panelAccount(t, "A", service.AccountTokens{AuthToken: "one"})
	first := runOne(t, f.Runner, a)
	if first.State != "verifying" || first.NextTry == nil || first.RewardValue != nil {
		t.Fatal(first)
	}
	c.StatusPath = "/new"
	c.StatusRule.Field = "attendance"
	if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Sub2API: &c}); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	db.Now = f.Now
	restarted := Runner{Config: service.Config{Store: db}}
	f.clock.Store(*first.NextTry + 1)
	visible.Store(true)
	b, err := restarted.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 1 || b.Accounts[0].State != "signed" || b.Accounts[0].RewardValue == nil || *b.Accounts[0].RewardValue != "12 points" || posts.Load() != 1 {
		t.Fatal(b, err)
	}
}

func TestForkChangedRulesAndMidnightBlockSubmit(t *testing.T) {
	for _, change := range []string{"config", "midnight"} {
		t.Run(change, func(t *testing.T) {
			c := sub2api.Config{StatusPath: "/state", SubmitPath: "/save", StatusRule: sub2api.StatusRule{Field: "checked"}, StatusSuccess: &sub2api.Rule{}}
			var f *fixture
			var posts atomic.Int32
			f = forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					posts.Add(1)
					return
				}
				if change == "config" {
					next := c
					next.SubmitPath = "/changed"
					if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Sub2API: &next}); err != nil {
						t.Error(err)
					}
				} else {
					f.clock.Add(2)
				}
				io.WriteString(w, `{"checked":false}`)
			}, c)
			if change == "midnight" {
				f.clock.Store(time.Date(2026, 11, 27, 23, 59, 59, 0, time.UTC).Unix())
			}
			a := f.panelAccount(t, "A", service.AccountTokens{AuthToken: "one"})
			r := runOne(t, f.Runner, a)
			if (change == "config" && r.Reason != "config_changed") || (change == "midnight" && r.Reason != "date_mismatch") || posts.Load() != 0 {
				t.Fatal(r, posts.Load())
			}
		})
	}
}

func TestForkUnconfirmedSubmissionExhaustsReadOnlyChecks(t *testing.T) {
	var posts atomic.Int32
	f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			w.WriteHeader(500)
			return
		}
		io.WriteString(w, `{"code":0,"data":{"checked_in_today":false}}`)
	}, sub2api.Config{StatusPath: "/today", SubmitPath: "/claim"})
	a := f.panelAccount(t, "A", service.AccountTokens{AuthToken: "one"})
	r := runOne(t, f.Runner, a)
	for range 2 {
		if r.State != "verifying" || r.NextTry == nil {
			t.Fatal(r)
		}
		f.clock.Store(*r.NextTry)
		b, err := f.Execute(t.Context(), "", "", true)
		if err != nil || len(b.Accounts) != 1 {
			t.Fatal(b, err)
		}
		r = b.Accounts[0]
	}
	if r.State != "unknown" || r.Reason != "no_record" || posts.Load() != 1 {
		t.Fatal(r, posts.Load())
	}
	if _, err := f.Verify(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	runOne(t, f.Runner, a)
	if posts.Load() != 1 {
		t.Fatal("unconfirmed POST was replayed")
	}
}

func TestForkRevokedSessionOnSubmitStopsRotation(t *testing.T) {
	var gets, posts atomic.Int32
	f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /prefix/status":
			gets.Add(1)
			io.WriteString(w, `{"code":0,"data":{"checked_in_today":false}}`)
		case "POST /prefix/check":
			posts.Add(1)
			w.WriteHeader(401)
			io.WriteString(w, `{"code":"SESSION_BINDING_MISMATCH"}`)
		default:
			t.Error("retried revoked session")
		}
	}, sub2api.Config{StatusPath: "/status", SubmitPath: "/check"})
	a := f.panelAccount(t, "A", service.AccountTokens{AuthToken: "one", Refresh: "old"})
	r := runOne(t, f.Runner, a)
	if r.State != "unknown" || r.Reason != "session_binding" || posts.Load() != 1 || gets.Load() != 1 {
		t.Fatal(r)
	}
	current, err := service.AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || !current.NeedsCredentials {
		t.Fatal("revocation was not persisted", err)
	}
}
