package checkin

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
	"signplex/internal/store"
)

// SignPlex is on December 1 in Shanghai. The upstream server still uses
// November 30 UTC, so its daily flag and the requested month can disagree.
func TestNewAPIRollover(t *testing.T) {
	for _, tc := range []struct {
		name           string
		signed, manual bool
	}{
		{"before_submit", true, false}, {"previous_receipt", false, false},
		{"manual_before_submit", true, true}, {"manual_previous_receipt", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			var rollover atomic.Bool
			const previous, target = "2026-11-30", "2026-12-01"
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET /prefix/api/status":
					io.WriteString(w, checkinFlags)
				case "GET /prefix/api/user/checkin?month=2026-12":
					status(w, !rollover.Load() && (tc.signed || posts.Load() != 0))
				case "POST /prefix/api/user/checkin":
					posts.Add(1)
					if !rollover.Load() {
						receipt(w, previous, 900)
					} else {
						receipt(w, target, 100)
					}
				case "GET /prefix/api/user/self":
					io.WriteString(w, `{"success":true,"data":{"quota":1000}}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
			})
			start := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
			f.clock.Store(start.Unix())
			if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: new("Asia/Shanghai")}); err != nil {
				t.Fatal(err)
			}
			a := f.account(t, "east", "fixture")
			run := runOne(t, f.Runner, a)
			var first int32
			if !tc.signed {
				first = 1
				if run.RemoteDay != previous || run.Reward != nil || run.RewardValue != nil || run.NewlySigned {
					t.Fatal("misattributed previous day's receipt", run)
				}
			}
			if run.Day != target || run.NextTry == nil || *run.NextTry <= start.Unix() || posts.Load() != first {
				t.Fatal("missing rollover check", run, posts.Load())
			}
			id := run.ID
			// Run every due check, including those beyond the normal retry budget.
			for i := 0; f.Now().Before(start.Add(5 * time.Hour)); i++ {
				if i >= 24 || run.NextTry == nil || *run.NextTry <= f.Now().Unix() {
					t.Fatal("stopped or excessive retries", run)
				}
				f.clock.Store(*run.NextTry)
				b, err := f.Execute(t.Context(), "", "", true)
				if err != nil || len(b.Accounts) != 1 || b.Accounts[0].ID != id || posts.Load() != first {
					t.Fatal("unexpected submit before midnight", b, err, posts.Load())
				}
				run = b.Accounts[0]
			}
			db, err := store.Open(t.Context(), f.dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.Now = f.Now
			f.Store = db
			f.clock.Store(start.Add(6 * time.Hour).Unix())
			rollover.Store(true)
			checked, err := f.Verify(t.Context(), id)
			if err != nil || checked.Complete() || checked.NextTry == nil || posts.Load() != first {
				t.Fatal("read-only check submitted or canceled recovery", checked, err, posts.Load())
			}
			observed := checked.NewAPIDay
			if observed == nil || !observed.Waiting || observed.LastSignedAt != start.Add(5*time.Hour).Unix() ||
				observed.FirstUnsignedAt != f.Now().Unix() || *checked.NextTry != f.Now().Add(time.Minute).Unix() {
				t.Fatal("lost rollover observation", observed)
			}
			if tc.manual {
				run = runOne(t, f.Runner, a)
			} else {
				f.clock.Store(*checked.NextTry)
				b, err := f.Execute(t.Context(), "", "", true)
				if err != nil || len(b.Accounts) != 1 {
					t.Fatal(b, err)
				}
				run = b.Accounts[0]
			}
			if run.ID != id || run.State != "signed" || run.RemoteDay != target || !run.NewlySigned || run.NextTry != nil ||
				run.Reward == nil || *run.Reward != 100 || posts.Load() != first+1 || run.NewAPIDay == nil ||
				run.NewAPIDay.Waiting || run.NewAPIDay.FirstUnsignedAt != observed.FirstUnsignedAt {
				t.Fatal("target not signed exactly once", run, posts.Load())
			}
			if replay := runOne(t, f.Runner, a); replay.NewlySigned || replay.ID != id || posts.Load() != first+1 {
				t.Fatal("replayed target", replay)
			}
			if !tc.signed {
				h, err := f.History(t.Context(), "", "", "", id)
				if err != nil || !strings.Contains(h[0].Attempts[1].Detail, previous) || !strings.Contains(h[0].Attempts[1].Detail, "900") {
					t.Fatal("original dated receipt lost", h, err)
				}
			}
		})
	}
}

func TestNewAPIRolloverRequiresEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, receiptDay string
		wantPosts        int32
	}{
		{"future_receipt", "2026-11-28", 1},
		{"older_receipt", "2026-11-25", 1},
		{"never_observed_signed", "2026-11-26", 1},
		{"changed_credentials", "2026-11-26", 1},
		{"undated", "", 1},
		{"lost", "", 1},
		{"lost_second", "2026-11-26", 2},
		{"repeated_receipt", "2026-11-26", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			var signed atomic.Bool
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					io.WriteString(w, checkinFlags)
				case r.Method == "POST":
					n := posts.Add(1)
					signed.Store(tc.name != "never_observed_signed")
					switch {
					case tc.name == "lost" || tc.name == "lost_second" && n == 2:
						abortResponse(w)
					case tc.name == "undated":
						io.WriteString(w, `{"success":true,"data":{"quota":300}}`)
					default:
						receipt(w, tc.receiptDay, 300)
					}
				default:
					status(w, signed.Load())
				}
			})
			a := f.account(t, "test", "fixture")
			run := runOne(t, f.Runner, a)
			if tc.name == "changed_credentials" {
				if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Token: "changed"}); err != nil {
					t.Fatal(err)
				}
			}
			for range 5 {
				signed.Store(false)
				f.clock.Add(1800)
				next := runOne(t, f.Runner, a)
				if next.ID != run.ID || next.Complete() || next.Reward != nil || next.RewardValue != nil {
					t.Fatal("credited the wrong day", next)
				}
				if tc.name == "changed_credentials" && next.Reason != "credential_changed" {
					t.Fatal("lost credential fence", next)
				}
			}
			if posts.Load() != tc.wantPosts {
				t.Fatalf("got %d submissions, want %d", posts.Load(), tc.wantPosts)
			}
		})
	}
}

func TestNewAPIRolloverNeedsMonthlyStatus(t *testing.T) {
	var phase, posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			io.WriteString(w, checkinFlags)
		case r.Method == "POST":
			posts.Add(1)
			receipt(w, today, 10)
		case r.URL.Path == "/prefix/api/user/self":
			io.WriteString(w, `{"success":true,"data":{"quota":10}}`)
		default:
			switch phase.Load() {
			case 0:
				status(w, true)
			case 1:
				io.WriteString(w, `{"success":true,"data":{"checked_in":true}}`)
			case 2:
				io.WriteString(w, `{"success":true,"data":{"checked_in":false}}`)
			default:
				status(w, false)
			}
		}
	})
	a := f.account(t, "test", "fixture")
	for i := range 3 {
		phase.Store(int32(i))
		run := runOne(t, f.Runner, a)
		if run.State != "verifying" || run.NextTry == nil || posts.Load() != 0 {
			t.Fatal("accepted daily boolean during rollover", run)
		}
		f.clock.Store(*run.NextTry)
	}
	phase.Store(3)
	b, err := f.Execute(t.Context(), "", "", true)
	if err != nil || b.NewlySigned != 1 || posts.Load() != 1 {
		t.Fatal("automatic recovery without a manual read", b, err)
	}
}

func TestNewAPIRolloverRateLimit(t *testing.T) {
	var reads, posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			io.WriteString(w, checkinFlags)
		case r.Method == "POST":
			posts.Add(1)
			receipt(w, today, 10)
		case r.URL.Path == "/prefix/api/user/self":
			io.WriteString(w, `{"success":true,"data":{"quota":10}}`)
		default:
			switch reads.Add(1) {
			case 1:
				status(w, true)
			case 2:
				w.Header().Set("Retry-After", "1800")
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				status(w, false)
			}
		}
	})
	a := f.account(t, "limited", "fixture")
	run := runOne(t, f.Runner, a)
	if run.NextTry == nil {
		t.Fatal(run)
	}
	f.clock.Store(*run.NextTry)
	run = runOne(t, f.Runner, a)
	if run.State != "verifying" || run.Reason != "rate_limit" || run.NextTry == nil || *run.NextTry != f.Now().Add(30*time.Minute).Unix() {
		t.Fatal("lost rate limit while waiting for rollover", run)
	}
	f.clock.Store(*run.NextTry - 1)
	runOne(t, f.Runner, a)
	if _, err := f.Verify(t.Context(), run.ID); err != nil || reads.Load() != 2 || posts.Load() != 0 {
		t.Fatal("manual operation bypassed Retry-After", err, reads.Load(), posts.Load())
	}
	f.clock.Store(*run.NextTry)
	b, err := f.Execute(t.Context(), "", "", true)
	if err != nil || b.NewlySigned != 1 || posts.Load() != 1 {
		t.Fatal("failed to resume after rate limit", b, err)
	}
}

func TestNewAPIRolloverExpiresAtSiteMidnight(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("submitted an expired task")
		}
		if r.URL.Path == "/prefix/api/status" {
			io.WriteString(w, checkinFlags)
			return
		}
		status(w, true)
	})
	midnight := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	f.clock.Store(midnight.Add(-30 * time.Second).Unix())
	if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: new("Asia/Shanghai")}); err != nil {
		t.Fatal(err)
	}
	a := f.account(t, "late", "fixture")
	run := runOne(t, f.Runner, a)
	if run.Day != today || run.NextTry == nil || *run.NextTry != midnight.Unix() {
		t.Fatal("waiting past site midnight", run)
	}
	f.clock.Store(midnight.Unix())
	b, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 1 || b.Accounts[0].ID != run.ID {
		t.Fatal(b, err)
	}
	expired := b.Accounts[0]
	if expired.State != "expired" || expired.Reason != "past_day" || expired.NextTry != nil || expired.NewAPIDay == nil || expired.NewAPIDay.Waiting {
		t.Fatal("rollover survived target day", expired)
	}
}

func TestNewAPIRolloverRateLimitPastMidnight(t *testing.T) {
	var reads, requests atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" {
			t.Error("unexpected submit")
		}
		if r.URL.Path == "/prefix/api/status" {
			io.WriteString(w, checkinFlags)
			return
		}
		switch reads.Add(1) {
		case 1:
			status(w, true)
		case 2:
			w.Header().Set("Retry-After", "1800")
			w.WriteHeader(http.StatusTooManyRequests)
		case 4:
			status(w, false, map[string]any{"checkin_date": today})
		default:
			status(w, false)
		}
	})
	midnight := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	retryAt := midnight.Add(25 * time.Minute)
	f.clock.Store(midnight.Add(-20 * time.Minute).Unix())
	a := f.account(t, "late", "fixture")
	run := runOne(t, f.Runner, a)
	f.clock.Store(midnight.Add(-5 * time.Minute).Unix())
	limited := runOne(t, f.Runner, a)
	before := requests.Load()
	if limited.Reason != "rate_limit" || limited.NextTry == nil || *limited.NextTry != retryAt.Unix() {
		t.Fatal("rate limit was not preserved", limited)
	}
	f.clock.Store(midnight.Add(-time.Second).Unix())
	if checked, err := f.Verify(t.Context(), run.ID); err != nil || checked.NextTry == nil || *checked.NextTry != retryAt.Unix() || reads.Load() != 2 {
		t.Fatal("read-only check bypassed Retry-After", checked, err, reads.Load())
	}
	f.clock.Store(midnight.Unix())
	b, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 0 || requests.Load() != before {
		t.Fatal("retried before Retry-After", b, err, requests.Load())
	}
	f.clock.Store(retryAt.Add(-time.Second).Unix())
	if checked, err := f.Verify(t.Context(), run.ID); err != nil || checked.NextTry == nil || *checked.NextTry != retryAt.Unix() || requests.Load() != before {
		t.Fatal("historical verification bypassed Retry-After", checked, err, requests.Load())
	}
	f.clock.Store(retryAt.Unix())
	b, err = f.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 1 || b.Accounts[0].State != "expired" || b.Accounts[0].NextTry != nil || requests.Load() != before+1 {
		t.Fatal("did not expire locally after Retry-After", b, err, requests.Load())
	}
	if r, err := f.Verify(t.Context(), run.ID); err != nil || r.State != "already_signed" || reads.Load() != 4 {
		t.Fatal("failed to confirm a historical record after Retry-After", r, err, reads.Load())
	}
}

func TestNewAPIRolloverRateLimitAfterMidnightStopsAutomaticChecks(t *testing.T) {
	var reads, requests atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" {
			t.Error("unexpected submit")
		}
		if r.URL.Path == "/prefix/api/status" {
			io.WriteString(w, checkinFlags)
			return
		}
		if reads.Add(1) == 1 {
			status(w, true)
			return
		}
		w.Header().Set("Retry-After", "1800")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	midnight := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	f.clock.Store(midnight.Add(-20 * time.Minute).Unix())
	a := f.account(t, "limited", "fixture")
	run := runOne(t, f.Runner, a)
	f.clock.Store(midnight.Add(-5 * time.Minute).Unix())
	limited := runOne(t, f.Runner, a)
	if limited.NextTry == nil || *limited.NextTry != midnight.Add(25*time.Minute).Unix() {
		t.Fatal("rate limit was not preserved", limited)
	}
	before := requests.Load()
	f.clock.Store(*limited.NextTry)
	b, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(b.Accounts) != 1 {
		t.Fatal(b, err)
	}
	expired := b.Accounts[0]
	if expired.ID != run.ID || expired.State != "expired" || expired.Reason != "past_day" || expired.NextTry != nil ||
		expired.NewAPIDay == nil || expired.NewAPIDay.Waiting || requests.Load() != before+1 {
		t.Fatal("post-midnight rate limit kept scheduling checks", expired, requests.Load())
	}
	f.clock.Add(int64((24 * time.Hour) / time.Second))
	if b, err = f.Execute(t.Context(), "", "", true); err != nil || len(b.Accounts) != 0 || requests.Load() != before+1 {
		t.Fatal("expired rollover task resumed automatically", b, err, requests.Load())
	}
}

func TestNewAPIRolloverStoppedReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name            string
		state           string
		previousReceipt bool
	}{{"unknown", "unknown", false}, {"failed", "failed", false}, {"needs_action", "needs_action", false}, {"previous_receipt", "unknown", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, posts atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					if !tc.previousReceipt || posts.Add(1) != 1 {
						t.Error("unexpected submit")
					}
					receipt(w, "2026-11-26", 7)
					return
				}
				if r.URL.Path == "/prefix/api/status" {
					io.WriteString(w, checkinFlags)
					return
				}
				n := reads.Add(1)
				status(w, n == 1 && !tc.previousReceipt || n > 1)
			})
			ctx := t.Context()
			run := runOne(t, f.Runner, f.account(t, "stopped", "fixture"))
			if _, err := f.DB.ExecContext(ctx, "UPDATE runs SET state=?,reason='network',next_try_at=NULL WHERE id=?", tc.state, run.ID); err != nil {
				t.Fatal(err)
			}
			checked, err := f.Verify(ctx, run.ID)
			if err != nil || checked.State != tc.state || checked.NextTry != nil || reads.Load() != 2+posts.Load() {
				t.Fatal("read-only inspection reactivated the run", checked, err)
			}
			f.clock.Add(1800)
			wantPosts := 0
			if tc.previousReceipt {
				wantPosts = 1
			}
			if b, err := f.Execute(ctx, "", "", true); err != nil || len(b.Accounts) != 0 || int(posts.Load()) != wantPosts {
				t.Fatal("unexpected automatic submission", b, err, posts.Load())
			}
		})
	}
}

func TestNewAPIRolloverLegacyPrecheck(t *testing.T) {
	var posts atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			io.WriteString(w, checkinFlags)
		case r.Method == "POST":
			posts.Add(1)
			receipt(w, today, 10)
		case r.URL.Path == "/prefix/api/user/self":
			io.WriteString(w, `{"success":true,"data":{"quota":10}}`)
		default:
			status(w, false)
		}
	})
	a := f.account(t, "legacy", "fixture")
	ctx := t.Context()
	items, err := f.manual(ctx, "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := items[0].id
	if _, err = f.DB.ExecContext(ctx, "UPDATE runs SET state='unknown',reason='no_record',retry_count=3 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	checked, err := f.Verify(ctx, id)
	if err != nil || checked.State != "unknown" || checked.NextTry != nil || posts.Load() != 0 {
		t.Fatal("read-only check restarted a stopped task", checked, err)
	}
	f.clock.Add(1800)
	if b, err := f.Execute(ctx, "", "", true); err != nil || len(b.Accounts) != 0 || posts.Load() != 0 {
		t.Fatal("unexpected background check", b, err)
	}
	if run := runOne(t, f.Runner, a); run.ID != id || !run.NewlySigned || posts.Load() != 1 {
		t.Fatal("manual recovery failed", run)
	}
}

func TestNewAPIUpstreamAhead(t *testing.T) {
	for _, targetExists := range []bool{true, false} {
		t.Run(map[bool]string{true: "target_exists", false: "later_record"}[targetExists], func(t *testing.T) {
			day, want, preview := "2026-11-28", "needs_action", "date_mismatch"
			if targetExists {
				day, want, preview = today, "already_signed", "already_signed"
			}
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected submission")
				}
				if r.URL.Path == "/prefix/api/status" {
					io.WriteString(w, checkinFlags)
					return
				}
				status(w, false, map[string]any{"checkin_date": day, "quota_awarded": 71})
			})
			a := f.account(t, "ahead", "fixture")
			test, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || test.Status != preview || !strings.Contains(test.Detail, "时区") {
				t.Fatal("missing timezone hint", test, err)
			}
			run := runOne(t, f.Runner, a)
			if run.State != want || run.NewAPIDay == nil || run.NewAPIDay.RecordOnly != targetExists || run.NewlySigned ||
				targetExists && (run.Reward == nil || *run.Reward != 71) || !targetExists && (run.NewAPIDay.LaterDay != day || run.Reward != nil) {
				t.Fatal("wrong target day status", run)
			}
		})
	}
}
