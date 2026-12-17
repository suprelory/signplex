package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/storetest"
)

const today = "2026-11-27"

type fixture struct {
	Runner
	dir   string
	site  service.Site
	clock *atomic.Int64
}

func setup(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := storetest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := new(atomic.Int64)
	clock.Store(time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC).Unix())
	db.Now = func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
	config := service.Config{Store: db}
	w := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
	s, err := w.AddSite(t.Context(), "test", srv.URL+"/prefix", "UTC", "0 8 * * *", 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{w, dir, s, clock}
}
func (f *fixture) account(t *testing.T, name, token string) service.Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, name, "", 0, "", service.AccountTokens{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func runOne(t *testing.T, w Runner, a service.Account) Run {
	t.Helper()
	b, err := w.Execute(t.Context(), "", a.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Accounts) != 1 {
		t.Fatalf("expected 1 run, got %+v", b)
	}
	return b.Accounts[0]
}
func flags(w http.ResponseWriter, enabled, turnstile bool) {
	json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]bool{"checkin_enabled": enabled, "turnstile_check": turnstile}})
}
func status(w http.ResponseWriter, checked bool, records ...map[string]any) {
	if records == nil {
		records = []map[string]any{}
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"stats": map[string]any{"checked_in_today": checked, "records": records}}})
}
func receipt(w http.ResponseWriter, day string, n int) {
	json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"checkin_date": day, "quota_awarded": n}})
}
func abortResponse(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		conn.Close()
	}
}

func TestSiteBatchIsolatesAccountsAndDoesNotRecountRewards(t *testing.T) {
	var probes, posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/prefix/api/status":
			if auth != "" || r.Header.Get("New-Api-User") != "" {
				t.Error("credential leaked to public endpoint")
			}
			probes.Add(1)
			w.Write([]byte(`{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":2.5}}`))
		case "/prefix/api/user/checkin":
			wantID := ""
			if auth == "Bearer work" {
				wantID = "41"
			}
			if r.Header.Get("New-Api-User") != wantID {
				t.Error("check-in used another account's user ID")
			}
			if auth == "Bearer expired" {
				w.WriteHeader(401)
				return
			}
			if auth != "Bearer work" && auth != "Bearer replacement" {
				t.Error("wrong account")
				w.WriteHeader(401)
				return
			}
			if r.Method == "GET" {
				if r.URL.Query().Get("month") != "2026-11" {
					t.Error("wrong month")
				}
				status(w, false)
				return
			}
			posts.Add(1)
			receipt(w, today, 12)
		default:
			http.NotFound(w, r)
		}
	})
	a, err := f.CreateAccount(t.Context(), f.site.ID, "work", "", 41, "", service.AccountTokens{Token: "work"})
	if err != nil {
		t.Fatal(err)
	}
	b := f.account(t, "personal", "expired")
	first, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || first.Completed != 1 || first.Total != 2 || first.NewQuota != 12 || first.NewRewardUSD == nil || *first.NewRewardUSD != "4.8" || posts.Load() != 1 || probes.Load() != 1 {
		t.Fatalf("first batch %+v %v", first, err)
	}
	for _, r := range first.Accounts {
		if r.AccountID == b.ID && (r.State != "needs_action" || r.Reason != "auth_invalid") {
			t.Fatalf("bad rejection %+v", r)
		}
	}
	second, err := f.Execute(t.Context(), "", a.ID, false)
	if err != nil || second.NewlySigned != 0 || second.Accounts[0].State != "signed" || second.NewRewardUSD == nil || *second.NewRewardUSD != "0" || probes.Load() != 1 {
		t.Fatalf("recount %+v", second)
	}
	if err = f.SetCredentials(t.Context(), b.ID, service.AccountTokens{Token: "replacement"}); err != nil {
		t.Fatal(err)
	}
	r := runOne(t, f.Runner, b)
	if r.State != "signed" || posts.Load() != 2 {
		t.Fatalf("rotation %+v", r)
	}
	h, err := f.History(t.Context(), f.site.ID, b.ID, today, r.ID)
	if err != nil || len(h) != 1 || len(h[0].Attempts) != 3 || h[0].Attempts[2].Version != 2 {
		t.Fatalf("attempt history %+v %v", h, err)
	}
}

func TestSiteAddressChangesDuringBatch(t *testing.T) {
	var f *fixture
	var probes atomic.Int32
	f = setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /prefix/api/status":
			flags(w, true, false)
		case "GET /prefix/api/user/checkin":
			status(w, false)
		case "POST /prefix/api/user/checkin":
			// The original submission reached the server before the address changed.
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{URL: new(f.site.BaseURL + "/moved"), AllowHTTP: true}); err != nil {
				t.Error(err)
			}
			receipt(w, today, 0)
		case "GET /prefix/moved/api/status":
			probes.Add(1)
			flags(w, false, false)
		default:
			t.Error("unexpected request after site move", r.URL.Path)
		}
	})
	f.account(t, "first", "one")
	f.account(t, "second", "two")
	batch, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || len(batch.Accounts) != 2 || batch.Accounts[0].State != "signed" || batch.Accounts[1].Reason != "feature_disabled" || probes.Load() != 1 {
		t.Fatal("lost receipt or reused capabilities from the old address", batch, err)
	}
}

func TestLegacyAccountRecoversAfterSettingUserID(t *testing.T) {
	var posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		if r.Header.Get("Authorization") == "Bearer expired" {
			w.Write([]byte(`{"success":false,"message":"无权进行此操作，access token 无效"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer legacy" {
			t.Error("missing account token")
		}
		switch r.Header.Get("New-Api-User") {
		case "":
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"success":false,"message":"无权进行此操作，未提供 New-Api-User"}`))
		case "57":
			if r.Method == http.MethodGet {
				status(w, false)
				return
			}
			posts.Add(1)
			receipt(w, today, 3)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"success":false,"message":"Unauthorized, New-Api-User does not match logged in user"}`))
		}
	})
	a := f.account(t, "legacy", "legacy")
	missing := runOne(t, f.Runner, a)
	if missing.State != "needs_action" || missing.Reason != "remote_user_id_required" {
		t.Fatalf("missing ID: %s %s", missing.State, missing.Reason)
	}
	setID := func(id int64) {
		t.Helper()
		if _, err := f.EditAccount(t.Context(), a.ID, service.AccountEdit{RemoteUserID: &id}); err != nil {
			t.Fatal(err)
		}
	}
	setID(58)
	if test, err := f.TestAccount(t.Context(), a.ID); err != nil || test.Status != "remote_user_id_invalid" {
		t.Fatalf("mismatched ID: %+v %v", test, err)
	}
	setID(57)
	if test, err := f.TestAccount(t.Context(), a.ID); err != nil || test.Status != "ready" {
		t.Fatalf("correct ID: %+v %v", test, err)
	}
	if run := runOne(t, f.Runner, a); run.ID != missing.ID || run.State != "signed" || posts.Load() != 1 {
		t.Fatalf("expected recovery of the same daily run: %+v", run)
	}
	if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "expired"}); err != nil {
		t.Fatal(err)
	}
	if test, err := f.TestAccount(t.Context(), a.ID); err != nil || test.Status != "auth_invalid" {
		t.Fatalf("legacy HTTP 200 invalid token: %+v %v", test, err)
	}
}

func TestSettingsReadFailureBeforeSubmitCanRetry(t *testing.T) {
	var posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			flags(w, true, false)
		case r.Method == "GET":
			status(w, false)
		default:
			posts.Add(1)
			receipt(w, today, 1)
		}
	})
	var reads atomic.Int32
	f.Client = newapi.New(nil, func(ctx context.Context) (string, error) {
		if reads.Add(1) == 3 {
			return "", errors.New("settings read interrupted")
		}
		return f.UserAgent(ctx)
	})
	account := f.account(t, "test", "test-token")
	run := runOne(t, f.Runner, account)
	if run.State != "pending" || run.Reason != "settings_unavailable" || run.NextTry == nil || posts.Load() != 0 {
		t.Fatalf("unexpected result before retry: %+v, POSTs %d", run, posts.Load())
	}
	f.clock.Store(*run.NextTry)
	if run = runOne(t, f.Runner, account); run.State != "signed" || posts.Load() != 1 {
		t.Fatalf("unexpected result after retry: %+v, POSTs %d", run, posts.Load())
	}
}

func TestDroppedReceiptOnlyReconciles(t *testing.T) {
	for _, committed := range []bool{true, false} {
		t.Run(map[bool]string{true: "record_found", false: "unknown_after_retries"}[committed], func(t *testing.T) {
			var posted atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/prefix/api/status" {
					flags(w, true, false)
					return
				}
				if r.Method == "POST" {
					posted.Add(1)
					abortResponse(w)
					return
				}
				if committed && posted.Load() > 0 {
					status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 0})
					return
				}
				status(w, false)
			})
			a := f.account(t, "user", "key")
			r := runOne(t, f.Runner, a)
			if committed {
				if r.State != "confirmed" || r.NewlySigned || r.Reward == nil || *r.Reward != 0 {
					t.Fatalf("bad recovery %+v", r)
				}
			} else {
				for range 2 {
					if r.State != "verifying" || r.NextTry == nil {
						t.Fatalf("bad retry %+v", r)
					}
					f.clock.Store(*r.NextTry)
					b, e := f.Execute(t.Context(), "", "", true)
					if e != nil || len(b.Accounts) != 1 {
						t.Fatalf("due %+v %v", b, e)
					}
					r = b.Accounts[0]
				}
				if r.State != "unknown" {
					t.Fatalf("expected unknown %+v", r)
				}
				r = runOne(t, f.Runner, a)
				if r.State == "signed" {
					t.Fatal("unverified reward")
				}
			}
			if posted.Load() != 1 {
				t.Fatalf("got %d submissions", posted.Load())
			}
		})
	}
}

func TestCapabilityAndEnvelopeDecisions(t *testing.T) {
	cases := []struct {
		name                        string
		enabled, turnstile, already bool
		reply, state                string
		count                       int32
	}{
		{"feature_off", false, false, false, "", "needs_action", 0},
		{"interactive", true, true, false, "", "needs_action", 0},
		{"manual_sign_before_challenge", true, true, true, "", "already_signed", 0},
		{"zero_reward", true, false, false, `{"success":true,"data":{"checkin_date":"2026-11-27","quota_awarded":0}}`, "signed", 1},
		{"http_200_business_failure", true, false, false, `{"success":false,"message":"unexpected"}`, "verifying", 1},
		{"empty_success", true, false, false, `{"success":true,"data":{}}`, "verifying", 1},
		{"duplicate", true, false, false, `{"success":false,"message_key":"Already checked in today"}`, "already_signed", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var posted atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/prefix/api/status" {
					flags(w, tc.enabled, tc.turnstile)
					return
				}
				if r.Method == "POST" {
					posted.Add(1)
					w.Write([]byte(tc.reply))
					return
				}
				if tc.already || tc.name == "duplicate" && posted.Load() > 0 {
					status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 3})
					return
				}
				status(w, false)
			})
			a := f.account(t, "a", "key")
			r := runOne(t, f.Runner, a)
			if r.State != tc.state || posted.Load() != tc.count {
				t.Fatalf("%+v posts=%d", r, posted.Load())
			}
			if tc.name == "zero_reward" && (r.Reward == nil || *r.Reward != 0) {
				t.Fatalf("zero reward lost: %+v", r)
			}
		})
	}
}

func TestIndependentConnectionsClaimOneDailyRun(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		if r.Method == "POST" {
			if posts.Add(1) == 1 {
				close(entered)
				<-release
			}
			receipt(w, today, 1)
			return
		}
		status(w, false)
	})
	a := f.account(t, "a", "key")
	if _, err := f.DB.Exec("UPDATE accounts SET next_due_at=? WHERE id=?", f.clock.Load(), a.ID); err != nil {
		t.Fatal(err)
	}
	other, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.Now = f.Now
	config := service.Config{Store: other}
	scheduled := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
	type outcome struct {
		b Batch
		e error
	}
	done := make(chan outcome, 1)
	go func() { b, e := scheduled.Execute(t.Context(), "", "", true); done <- outcome{b, e} }()
	select {
	case <-entered:
	case o := <-done:
		t.Fatalf("scheduler stopped before submit %+v", o)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("scheduler did not submit")
	}
	manual, err := f.Execute(t.Context(), "", a.ID, false)
	close(release)
	o := <-done
	if err != nil || o.e != nil || len(manual.Accounts) != 1 || len(o.b.Accounts) != 1 || manual.Accounts[0].ID != o.b.Accounts[0].ID || manual.Accounts[0].State != "submitting" || o.b.NewlySigned != 1 || posts.Load() != 1 {
		t.Fatalf("manual=%+v scheduled=%+v %v", manual, o, err)
	}
}

func TestRestartReconcilesOriginalMonthAndCredentialVersion(t *testing.T) {
	var gotMonth atomic.Value
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/prefix/api/status" && r.Header.Get("Authorization") == "" && r.Header.Get("New-Api-User") == "" {
			w.Write([]byte(`{"success":true,"data":{"quota_per_unit":500000}}`))
			return
		}
		if r.Method != "GET" || r.URL.Path != "/prefix/api/user/checkin" {
			t.Error("recovery issued an unexpected request")
			http.Error(w, "unexpected", 400)
			return
		}
		gotMonth.Store(r.URL.Query().Get("month"))
		status(w, false, map[string]any{"checkin_date": today, "quota_awarded": 9})
	})
	a := f.account(t, "a", "old")
	items, err := f.manual(t.Context(), "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.claim(t.Context(), items[0].id, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.beginSubmit(t.Context(), &j, 200); err != nil {
		t.Fatal(err)
	}
	f.clock.Store(time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC).Unix())
	if err = f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "new"}); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Now = f.Now
	config := service.Config{Store: db}
	w := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
	b, err := w.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 1 || b.Accounts[0].State != "unknown" || b.Accounts[0].Reason != "credential_changed" {
		t.Fatalf("recovery %+v %v", b, err)
	}
	r, err := w.Verify(t.Context(), j.ID)
	if err != nil || r.State != "confirmed" || r.RewardValue == nil || *r.RewardValue != "0.000018" || gotMonth.Load() != "2026-11" {
		t.Fatalf("verify %+v %v", r, err)
	}
	h, err := w.History(t.Context(), "", "", "", j.ID)
	if err != nil || len(h[0].Attempts) != 3 || h[0].Attempts[1].Code != "interrupted" {
		t.Fatalf("history %+v %v", h, err)
	}
}

func TestRateLimitAndMissingStatusFields(t *testing.T) {
	var reads, posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		if r.Method == "POST" {
			posts.Add(1)
			return
		}
		if reads.Add(1) == 1 {
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{"success":true,"data":{"stats":{"records":[]}}}`))
	})
	a := f.account(t, "a", "key")
	r := runOne(t, f.Runner, a)
	if r.State != "pending" || r.NextTry == nil || *r.NextTry < f.clock.Load()+600 {
		t.Fatalf("rate limit %+v", r)
	}
	runOne(t, f.Runner, a)
	if reads.Load() != 1 {
		t.Fatal("retried before Retry-After")
	}
	f.clock.Store(*r.NextTry)
	r = runOne(t, f.Runner, a)
	if r.State != "failed" || r.Reason != "invalid_response" || posts.Load() != 0 {
		t.Fatalf("bad response %+v", r)
	}
}

func TestConfigurationAndLocalMidnightAreRecheckedAtSubmit(t *testing.T) {
	for _, change := range []string{"rotate", "remote_user_id", "address", "pause", "midnight"} {
		t.Run(change, func(t *testing.T) {
			checked := make(chan struct{})
			release := make(chan struct{})
			var posts atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/prefix/api/status" {
					flags(w, true, false)
					return
				}
				if r.Method == "POST" {
					posts.Add(1)
					receipt(w, today, 1)
					return
				}
				close(checked)
				select {
				case <-release:
					status(w, false)
				case <-r.Context().Done():
				}
			})
			zone := "Asia/Shanghai"
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: &zone}); err != nil {
				t.Fatal(err)
			}
			f.clock.Store(time.Date(2026, 11, 30, 15, 59, 59, 0, time.UTC).Unix())
			a := f.account(t, "a", "original")
			type result struct {
				batch Batch
				err   error
			}
			done := make(chan result, 1)
			go func() { b, e := f.Execute(t.Context(), "", a.ID, false); done <- result{b, e} }()
			select {
			case <-checked:
			case res := <-done:
				t.Fatalf("check never started: %+v", res)
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("check never started")
			}
			var err error
			wantState, wantReason := "needs_action", "credential_changed"
			switch change {
			case "rotate":
				err = f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "replacement"})
			case "remote_user_id":
				userID := int64(123)
				_, err = f.EditAccount(t.Context(), a.ID, service.AccountEdit{RemoteUserID: &userID})
			case "address":
				_, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{URL: new("https://moved.invalid")})
				wantReason = "config_changed"
			case "pause":
				enabled := false
				_, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Enabled: &enabled})
				wantReason = "paused"
			case "midnight":
				f.clock.Add(2)
				wantState, wantReason = "expired", "past_day"
			}
			close(release)
			res := <-done
			if err != nil || res.err != nil || res.batch.Total != 1 {
				t.Fatalf("run %+v, config error %v", res, err)
			}
			r := res.batch.Accounts[0]
			if r.Day != "2026-11-30" || r.State != wantState || r.Reason != wantReason || posts.Load() != 0 {
				t.Fatalf("unexpected %s result %+v; posts=%d", change, r, posts.Load())
			}
		})
	}
}

func TestStopAtRedirect(t *testing.T) {
	var forwarded atomic.Int32
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded.Add(1) }))
	defer dst.Close()
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		http.Redirect(w, r, dst.URL, http.StatusTemporaryRedirect)
	})
	a := f.account(t, "a", "key")
	r := runOne(t, f.Runner, a)
	if r.Reason != "redirect" || forwarded.Load() != 0 {
		t.Fatalf("%+v forwarded=%d", r, forwarded.Load())
	}
}

func TestScheduleInheritanceAndPause(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("configuration issued remote request") })
	a := f.account(t, "default", "one")
	b, err := f.CreateAccount(t.Context(), f.site.ID, "override", "0 11 * * *", 0, "", service.AccountTokens{Token: "two"})
	if err != nil {
		t.Fatal(err)
	}
	expr := "0 12 * * *"
	if _, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Cron: &expr}); err != nil {
		t.Fatal(err)
	}
	a, err = service.AccountByID(t.Context(), f.DB, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC).Unix(); a.NextDue == nil || *a.NextDue != want {
		t.Fatalf("inherited next %v", a.NextDue)
	}
	override, err := service.AccountByID(t.Context(), f.DB, b.ID)
	if err != nil || *override.NextDue != *b.NextDue {
		t.Fatal("override rescheduled")
	}
	on := false
	if _, err = f.EditAccount(t.Context(), b.ID, service.AccountEdit{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if err = f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "two"}); err == nil {
		t.Fatal("duplicate PAT allowed")
	}
	s, err := f.AddSite(t.Context(), "other", "https://example.invalid", "UTC", expr, 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.CreateAccount(t.Context(), s.ID, "default", "", 0, "", service.AccountTokens{Token: "one"}); err != nil {
		t.Fatal(err)
	}
	f.clock.Store(time.Date(2026, 12, 1, 11, 59, 0, 0, time.UTC).Unix())
	batch, err := f.Execute(context.Background(), "", "", true)
	if err != nil || batch.Total != 0 {
		t.Fatalf("caught up a past day %+v %v", batch, err)
	}
}

func TestDelayedAccountRunsAtStoredTimeAfterRestart(t *testing.T) {
	var posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			flags(w, true, false)
		case r.Method == http.MethodPost:
			posts.Add(1)
			receipt(w, today, 1)
		default:
			status(w, false)
		}
	})
	ctx := t.Context()
	expr, window := "20 8 * * *", 20
	if _, err := f.EditSite(ctx, f.site.ID, service.SiteEdit{Cron: &expr, RandomDelayMinutes: &window}); err != nil {
		t.Fatal(err)
	}
	a := f.account(t, "inherited", "one")
	b, err := f.CreateAccount(ctx, f.site.ID, "override", "0 12 * * *", 0, "", service.AccountTokens{Token: "two"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 27, 8, 20, 0, 0, time.UTC).Unix()
	noon := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC).Unix()
	checkWindow := func(due *int64, start int64) {
		t.Helper()
		if due == nil || *due < start || *due > start+20*60 || (*due-start)%60 != 0 {
			t.Fatalf("invalid drawn time %v for base %d", due, start)
		}
	}
	checkWindow(a.NextDue, base)
	checkWindow(b.NextDue, noon)
	// Pin a valid draw to exercise the entire delay window without wall-clock waits.
	const delay = 20 * 60
	if _, err := f.DB.Exec("UPDATE accounts SET next_due_at=? WHERE id=?", base+delay, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Now = f.Now
	config := service.Config{Store: db}
	runner := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
	f.clock.Store(base + delay - 1)
	name := "renamed"
	if _, err = runner.EditSite(ctx, f.site.ID, service.SiteEdit{Name: &name, RandomDelayMinutes: &window}); err != nil {
		t.Fatal(err)
	}
	if batch, err := runner.Execute(ctx, "", "", true); err != nil || batch.Total != 0 || posts.Load() != 0 {
		t.Fatalf("early scheduled submission: %+v %v", batch, err)
	}
	if r := runOne(t, runner, b); !r.NewlySigned {
		t.Fatal("manual check-in did not run immediately")
	}
	f.clock.Store(base + delay)
	if batch, err := runner.Execute(ctx, "", "", true); err != nil || batch.NewlySigned != 1 || batch.Accounts[0].AccountID != a.ID || posts.Load() != 2 {
		t.Fatalf("scheduled run: %+v %v", batch, err)
	}
	next, err := service.AccountByID(ctx, db.DB, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkWindow(next.NextDue, base+86400)
	// Changing just the window preserves the pending cron occurrence, including
	// an overridden account whose base time has already passed.
	f.clock.Store(noon + 5*60)
	off := 0
	if _, err = runner.EditSite(ctx, f.site.ID, service.SiteEdit{RandomDelayMinutes: &off}); err != nil {
		t.Fatal(err)
	}
	next, err = service.AccountByID(ctx, db.DB, b.ID)
	if err != nil || next.NextDue == nil || *next.NextDue != noon {
		t.Fatalf("updating the window skipped the pending override: %+v %v", next, err)
	}
	if batch, err := runner.Execute(ctx, "", "", true); err != nil || batch.NewlySigned != 0 || posts.Load() != 2 {
		t.Fatalf("manual and delayed triggers submitted twice: %+v %v", batch, err)
	}
}
