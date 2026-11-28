package checkin

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/service"
	"signplex/internal/sub2api"
)

func TestTurnstileCheckinAndOriginalSiteVerification(t *testing.T) {
	var completedOutside atomic.Bool
	var reads atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/prefix/api/status":
			flags(w, true, true)
		case r.Method == "GET" && r.URL.Path == "/prefix/api/user/checkin":
			reads.Add(1)
			checked := completedOutside.Load() || r.Header.Get("Authorization") == "Bearer other"
			fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t}}`, checked)
		default:
			t.Error("unexpected submission or balance request", r.Method, r.URL.Path)
		}
	})
	ctx := t.Context()
	a := f.account(t, "first", "first")
	f.account(t, "other", "other")
	if _, err := f.DB.Exec("INSERT INTO account_balances(account_id,credential_version,usd,balance_at,rate_source,reason) VALUES(?,1,'8.25',123,'site','')", a.ID); err != nil {
		t.Fatal(err)
	}
	preview, err := f.TestAccount(ctx, a.ID)
	if err != nil || preview.Status != "interaction_required" || preview.Challenge != "turnstile" {
		t.Fatal(preview, err)
	}
	// Run the same batch through the scheduler and the manual entry point.
	if _, err = f.DB.Exec("UPDATE accounts SET next_due_at=?", f.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	var id int64
	for _, scheduled := range []bool{true, false} {
		siteID := f.site.ID
		if scheduled {
			siteID = ""
		}
		b, err := f.Execute(ctx, siteID, "", scheduled)
		if err != nil || b.Total != 2 || b.Completed != 1 || b.NewlySigned != 0 {
			t.Fatal("batch did not isolate accounts", b, err)
		}
		for _, run := range b.Accounts {
			if run.AccountID == a.ID {
				if run.State != "needs_action" || run.Reason != "interaction_required" || run.Challenge != "turnstile" || id != 0 && id != run.ID {
					t.Fatal(run)
				}
				id = run.ID
			} else if run.State != "already_signed" || run.Challenge != "" {
				t.Fatal(run)
			}
		}
	}
	pending, err := f.Verify(ctx, id)
	if err != nil || pending.State != "needs_action" || pending.version != nil {
		t.Fatal(pending, err)
	}
	completedOutside.Store(true)
	done, err := f.Verify(ctx, id)
	if err != nil || done.State != "already_signed" || done.NewlySigned || done.Day != today || done.RemoteDay != today {
		t.Fatal(done, err)
	}
	before := reads.Load()
	if repeated, err := f.Verify(ctx, id); err != nil || repeated.ID != id || reads.Load() != before {
		t.Fatal("completed verification was repeated", err)
	}
	cached, err := service.CachedBalance(ctx, f.DB, a)
	if err != nil || cached.USD == nil || *cached.USD != "8.25" || cached.At == nil || *cached.At != 123 {
		t.Fatal("original site check-in overwrote balance", err)
	}
	h, err := f.History(ctx, "", "", "", id)
	if err != nil || len(h) != 1 || len(h[0].Attempts) != 4 || h[0].Attempts[0].Challenge != "turnstile" || h[0].Attempts[3].Step != "verify" {
		t.Fatal("lost challenge or read-only verification", h, err)
	}
}

func TestTurnstilePageAfterNewAPIPostKeepsSubmitIntent(t *testing.T) {
	var posted atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			flags(w, true, false)
		case r.Method == "POST":
			posted.Add(1)
			w.WriteHeader(403)
			io.WriteString(w, `<html><div class="cf-turnstile"></div></html>`)
		default:
			status(w, false)
		}
	})
	a := f.account(t, "member", "test-key")
	run := runOne(t, f.Runner, a)
	if run.State != "unknown" || run.Challenge != "turnstile" || run.version == nil {
		t.Fatal("challenge page treated as a rejected or confirmed write", run)
	}
	runOne(t, f.Runner, a)
	if posted.Load() != 1 {
		t.Fatal("resubmitted after an ambiguous receipt")
	}
}

func TestSub2APITurnstileStopsAtChallengedStep(t *testing.T) {
	for _, step := range []string{"status", "submit"} {
		t.Run(step, func(t *testing.T) {
			var posts atomic.Int32
			f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
				} else if step == "submit" {
					fmt.Fprint(w, `{"code":0,"data":{"checked":false}}`)
					return
				}
				w.WriteHeader(400)
				fmt.Fprint(w, `{"code":400,"reason":"TURNSTILE_VERIFICATION_FAILED"}`)
			}, sub2api.Config{StatusPath: "/state", SubmitPath: "/sign", StatusRule: sub2api.StatusRule{Field: "data.checked"}})
			a := f.panelAccount(t, "member", service.AccountTokens{AuthToken: "test-key"})
			test, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || (test.Challenge == "turnstile") != (step == "status") || posts.Load() != 0 {
				t.Fatal(test, err)
			}
			run := runOne(t, f.Runner, a)
			if run.Reason != "interaction_required" || run.Challenge != "turnstile" {
				t.Fatal(run)
			}
			if step == "status" && (run.State != "needs_action" || posts.Load() != 0) ||
				step == "submit" && (run.State != "unknown" || run.version == nil || posts.Load() != 1) {
				t.Fatal("incorrect submit boundary", run)
			}
		})
	}
}
