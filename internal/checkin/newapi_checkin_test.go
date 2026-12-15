package checkin

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/service"
	"signplex/internal/store"
)

const checkinFlags = `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":500000}}`

func TestNewAPIDailyCheckin(t *testing.T) {
	for _, tc := range []struct {
		name, submit, state, usd string
		awarded                  *int64
		already, bare, mixed     bool
	}{
		{name: "paid_receipt", submit: `{"success":true,"data":{"quota":250000}}`, state: "signed", awarded: new(int64(250000)), usd: "0.500000", bare: true},
		{name: "zero", submit: `{"success":true,"data":{"quota":0}}`, state: "signed", awarded: new(int64(0)), usd: "0"},
		{name: "reward_omitted", submit: `{"success":true}`, state: "signed"},
		{name: "mixed_without_reward", mixed: true, submit: `{"success":true,"data":{}}`, state: "signed"},
		{name: "prechecked", already: true, state: "already_signed"},
		{name: "lost_receipt", state: "confirmed"},
		{name: "duplicate", submit: `{"success":false,"message_key":"Already checked in today"}`, state: "already_signed"},
		{name: "malformed_quota", submit: `{"success":true,"data":{"quota":"private-value"}}`, state: "confirmed"},
		{name: "partial_dated_receipt", submit: `{"success":true,"data":{"quota":14,"checkin_date":"2026-11-27"}}`, state: "confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, months, bare, balances atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/prefix/api/status":
					io.WriteString(w, checkinFlags)
				case r.Method == "POST" && r.URL.RequestURI() == "/prefix/api/user/checkin":
					posts.Add(1)
					if tc.submit == "" {
						abortResponse(w)
						return
					}
					io.WriteString(w, tc.submit)
				case r.Method == "GET" && r.URL.Path == "/prefix/api/user/checkin":
					switch r.URL.RawQuery {
					case "month=2026-11":
						months.Add(1)
						if tc.bare {
							io.WriteString(w, `{"success":true,"data":{}}`)
							return
						}
					case "":
						bare.Add(1)
					default:
						t.Error("unexpected check-in month", r.URL.RawQuery)
					}
					checked := tc.already || posts.Load() != 0
					if tc.mixed {
						records := "[]"
						if checked {
							records = `[{"checkin_date":"2026-11-27"}]`
						}
						fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t,"stats":{"checked_in_today":%t,"records":%s}}}`, checked, checked, records)
						return
					}
					fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t,"quota":987654}}`, checked)
				case r.Method == "GET" && r.URL.Path == "/prefix/api/user/self":
					balances.Add(1)
					io.WriteString(w, `{"success":true,"data":{"quota":750000}}`)
				default:
					t.Error("unexpected request", r.Method, r.URL)
				}
			})
			a := f.account(t, "daily", "test-token")
			r := runOne(t, f.Runner, a)
			if r.State != tc.state || r.NewlySigned != (tc.state == "signed") || r.RemoteDay != today {
				t.Fatalf("result %+v", r)
			}
			if (r.Reward == nil) != (tc.awarded == nil) || r.Reward != nil && *r.Reward != *tc.awarded ||
				(r.RewardValue == nil) != (tc.usd == "") || r.RewardValue != nil && (*r.RewardValue != tc.usd || r.RewardSource != quotaUSD) {
				t.Fatalf("incorrect reward %+v", r)
			}
			// All entry points reuse a completed task, including its balance reading.
			if replay := runOne(t, f.Runner, a); replay.NewlySigned || replay.ID != r.ID {
				t.Fatal("completed task counted again", replay)
			}
			if _, err := f.Verify(t.Context(), r.ID); err != nil {
				t.Fatal(err)
			}
			wantPosts, wantStatus := int32(1), int32(2)
			if tc.already {
				wantPosts, wantStatus = 0, 1
			}
			if months.Load() != wantStatus || posts.Load() != wantPosts || tc.bare && bare.Load() != wantStatus || !tc.bare && bare.Load() != 0 {
				t.Fatalf("monthly %d, bare %d, POST %d", months.Load(), bare.Load(), posts.Load())
			}
			wantBalances := int32(1)
			if tc.state == "already_signed" {
				wantBalances = 0
			}
			if balances.Load() != wantBalances {
				t.Fatal("balance reads", balances.Load())
			}
			if wantBalances != 0 {
				var quota int64
				var usd string
				if err := f.DB.QueryRow("SELECT quota,usd FROM account_balances WHERE account_id=?", a.ID).Scan(&quota, &usd); err != nil || quota != 750000 || usd != "1.500000" {
					t.Fatalf("stored balance %d %s: %v", quota, usd, err)
				}
			}
			h, err := f.History(t.Context(), "", "", "", r.ID)
			if err != nil || len(h) != 1 || len(h[0].Attempts) != int(wantPosts+wantStatus) {
				t.Fatalf("history %+v: %v", h, err)
			}
			for _, attempt := range h[0].Attempts {
				path := newapi.CheckinPath
				if attempt.Step != "submit" && !tc.bare {
					path += "?month=2026-11"
				}
				if attempt.Endpoint != path || (attempt.HTTP == nil || *attempt.HTTP != 200) && !(attempt.Step == "submit" && tc.name == "lost_receipt") {
					t.Errorf("incorrect request details %+v", attempt)
				}
			}
			if tc.name == "malformed_quota" {
				attempt := h[0].Attempts[1]
				if attempt.Code != "invalid_response" || attempt.Detail != "data.quota 应为整数，收到字符串" {
					t.Errorf("unexpected receipt diagnostic %+v", attempt)
				}
			}
		})
	}
}

func TestNewAPIDailyReceiptSurvivesRestart(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		t.Run(map[bool]string{false: "same_credentials", true: "changed_credentials"}[rotate], func(t *testing.T) {
			var visible atomic.Bool
			var posts, balances atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					io.WriteString(w, checkinFlags)
				case r.URL.Path == "/prefix/api/user/self":
					balances.Add(1)
					io.WriteString(w, `{"success":true,"data":{"quota":0}}`)
				case r.Method == "POST":
					posts.Add(1)
					io.WriteString(w, `{"success":true,"data":{"quota":50000}}`)
				default:
					fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t}}`, visible.Load())
				}
			})
			a := f.account(t, "daily", "original")
			pending := runOne(t, f.Runner, a)
			if pending.State != "verifying" || !pending.accepted || pending.receiptQuota == nil || *pending.receiptQuota != 50000 ||
				pending.RewardValue != nil || pending.Reward != nil || pending.RemoteDay != "" || pending.NextTry == nil || balances.Load() != 0 {
				t.Fatalf("unverified receipt %+v", pending)
			}
			db, err := store.Open(t.Context(), f.dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.Now = f.Now
			config := service.Config{Store: db}
			restarted := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
			f.clock.Store(*pending.NextTry)
			visible.Store(true)
			if rotate {
				if err := restarted.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "replacement"}); err != nil {
					t.Fatal(err)
				}
			}
			b, err := restarted.Execute(t.Context(), "", "", true)
			if err != nil || len(b.Accounts) != 1 {
				t.Fatalf("recovery %+v: %v", b, err)
			}
			r := b.Accounts[0]
			if rotate {
				r, err = restarted.Verify(t.Context(), pending.ID)
				if err != nil || r.State != "unknown" || r.Reason != "credential_changed" || r.Reward != nil || balances.Load() != 0 {
					t.Fatalf("old receipt credited to replacement account %+v: %v", r, err)
				}
			} else if r.State != "signed" || r.Reward == nil || *r.Reward != 50000 || b.NewlySigned != 1 || b.NewRewardUSD == nil || *b.NewRewardUSD != "0.1" || balances.Load() != 1 {
				t.Fatalf("lost accepted receipt %+v", b)
			}
			if posts.Load() != 1 {
				t.Fatal("POSTs after restart", posts.Load())
			}
		})
	}
}

func TestNewAPIReadOnlyDiagnostics(t *testing.T) {
	var requests atomic.Int32
	var valid atomic.Bool
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write", r.Method)
		}
		requests.Add(1)
		switch {
		case r.URL.Path == "/prefix/api/status":
			io.WriteString(w, checkinFlags)
		case r.URL.RawQuery != "":
			io.WriteString(w, `{"success":true,"data":{}}`)
		case valid.Load():
			io.WriteString(w, `{"success":true,"data":{"checked_in":false}}`)
		default:
			io.WriteString(w, `{"success":true,"data":{"checked_in":"private-token"}}`)
		}
	})
	a := f.account(t, "daily", "private-token")
	preview, err := f.TestAccount(t.Context(), a.ID)
	if err != nil || preview.Status != "invalid_response" || preview.HTTP != 200 || preview.Endpoint != newapi.CheckinPath ||
		preview.Detail != "data.checked_in 应为布尔值，收到字符串" {
		t.Fatalf("test connection %+v: %v", preview, err)
	}
	r := runOne(t, f.Runner, a)
	h, err := f.History(t.Context(), "", "", "", r.ID)
	if err != nil || r.State != "failed" || len(h) != 1 || len(h[0].Attempts) != 1 {
		t.Fatalf("history %+v: %v", h, err)
	}
	step := h[0].Attempts[0]
	if step.Step != "status" || step.Endpoint != preview.Endpoint || step.HTTP == nil || *step.HTTP != 200 || step.Detail != preview.Detail || requests.Load() != 6 {
		t.Fatalf("status step %+v, requests %d", step, requests.Load())
	}
	valid.Store(true)
	preview, err = f.TestAccount(t.Context(), a.ID)
	if err != nil || preview.Status != "ready" || preview.Field != "data.checked_in" || string(preview.Value) != "false" || requests.Load() != 9 {
		t.Fatalf("valid read-only preview %+v: %v", preview, err)
	}
}

func TestNewAPIReceiptForPreviousDay(t *testing.T) {
	const target, previous = "2026-11-29", "2026-11-28"
	var reads, posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /prefix/api/status":
			io.WriteString(w, checkinFlags)
		case "POST /prefix/api/user/checkin":
			posts.Add(1)
			receipt(w, previous, 100)
		case "GET /prefix/api/user/checkin?month=2026-11":
			read := reads.Add(1)
			switch read {
			case 1:
				status(w, false)
			case 2, 3:
				// After the POST the site is signed on the 28th. At 09:25 in
				// Shanghai its daily flag has reset, with the same monthly record.
				status(w, read == 2, map[string]any{"checkin_date": previous, "quota_awarded": 100})
			default:
				status(w, true, map[string]any{"checkin_date": target, "quota_awarded": 7})
			}
		case "GET /prefix/api/user/self":
			io.WriteString(w, `{"success":true,"data":{"quota":1000}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	zone := "Asia/Shanghai"
	f.clock.Store(time.Date(2026, 11, 28, 18, 57, 0, 0, time.UTC).Unix())
	if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: &zone}); err != nil {
		t.Fatal(err)
	}
	a := f.account(t, "monthly", "test-token")
	run := runOne(t, f.Runner, a)
	if run.Day != target || run.RemoteDay != previous || run.Reward != nil || run.Reason != "no_record" || run.Complete() {
		t.Fatal(run)
	}

	f.clock.Store(time.Date(2026, 11, 29, 1, 25, 0, 0, time.UTC).Unix())
	run, err := f.Verify(t.Context(), run.ID)
	if err != nil || run.RemoteDay != previous || run.NextTry == nil || *run.NextTry <= f.Now().Unix() {
		t.Fatal(run, err)
	}
	history, err := f.History(t.Context(), "", "", "", run.ID)
	if err != nil || len(history) != 1 || len(history[0].Attempts) != 4 {
		t.Fatal(history, err)
	}
	attempts := history[0].Attempts
	if !strings.Contains(attempts[1].Detail, previous) || !strings.Contains(attempts[1].Detail, target) ||
		!strings.Contains(attempts[2].Detail, "checked_in_today = true") || !strings.Contains(attempts[3].Detail, "checked_in_today = false") || !strings.Contains(attempts[3].Detail, target) {
		t.Fatal(attempts)
	}

	// The user has since checked in on the upstream site.
	run, err = f.Verify(t.Context(), run.ID)
	if err != nil || run.State != "confirmed" || run.NewlySigned || run.RemoteDay != target || run.Reward == nil || *run.Reward != 7 ||
		run.NextTry != nil || posts.Load() != 1 || reads.Load() != 4 {
		t.Fatal(run, err, posts.Load(), reads.Load())
	}
}

func TestNewAPIDailyCheckinAcrossMidnight(t *testing.T) {
	for _, crossing := range []string{"initial_read", "submit", "verify_read"} {
		t.Run(crossing, func(t *testing.T) {
			const day = "2026-11-30"
			start := time.Date(2026, 11, 30, 15, 59, 59, 0, time.UTC)
			var clock atomic.Int64
			clock.Store(start.Unix())
			var historical atomic.Bool
			var reads, posts, balances atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					io.WriteString(w, checkinFlags)
				case r.URL.Path == "/prefix/api/user/self":
					balances.Add(1)
					io.WriteString(w, `{"success":true,"data":{"quota":10}}`)
				case r.Method == "POST":
					posts.Add(1)
					if crossing == "submit" {
						clock.Add(2)
					}
					io.WriteString(w, `{"success":true,"data":{"quota":50000}}`)
				default:
					if r.URL.RawQuery != "month=2026-11" {
						t.Error("unexpected historical lookup", r.URL)
					}
					n := reads.Add(1)
					if historical.Load() {
						status(w, false, map[string]any{"checkin_date": day})
						return
					}
					if crossing == "initial_read" && n == 1 || crossing == "verify_read" && n == 2 {
						clock.Add(2)
					}
					fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t}}`, clock.Load() > start.Unix())
				}
			})
			f.Store.Now = func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
			zone := "Asia/Shanghai"
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: &zone}); err != nil {
				t.Fatal(err)
			}
			a := f.account(t, "daily", "token")
			r := runOne(t, f.Runner, a)
			if r.Day != day || r.Complete() || r.Reward != nil || r.RewardValue != nil || balances.Load() != 0 {
				t.Fatalf("credited an undated result from the new day %+v", r)
			}
			if crossing == "initial_read" {
				if r.State != "expired" || posts.Load() != 0 || reads.Load() != 1 {
					t.Fatalf("midnight precheck %+v", r)
				}
				return
			}
			if r.State != "unknown" || r.Reason != "date_mismatch" || r.accepted != (crossing == "verify_read") {
				t.Fatalf("ambiguous submission %+v", r)
			}
			historical.Store(true)
			resolved, err := f.Verify(t.Context(), r.ID)
			if err != nil || resolved.RemoteDay != day || posts.Load() != 1 || balances.Load() != 1 {
				t.Fatalf("historical verification %+v: %v", resolved, err)
			}
			if crossing == "submit" && (resolved.State != "confirmed" || resolved.NewlySigned || resolved.Reward != nil) {
				t.Fatalf("cross-midnight receipt counted as new %+v", resolved)
			}
			if crossing == "verify_read" && (resolved.State != "signed" || !resolved.NewlySigned || resolved.Reward == nil || *resolved.Reward != 50000) {
				t.Fatalf("same-day receipt was lost %+v", resolved)
			}
		})
	}
}
