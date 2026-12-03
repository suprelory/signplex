package checkin

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/agentrouter"
	"signplex/internal/service"
)

func TestAgentRouterDailyLoginWithRedirectingLogs(t *testing.T) {
	var posts, logs atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			w.Header().Set("Set-Cookie", "session=member; Path=/prefix")
			fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
		case "/prefix" + agentrouter.LogPath:
			if logs.Add(1) != posts.Load() {
				t.Error("looked up logs before the daily login")
			}
			w.Header().Set("Location", "/prefix/login?redirect_secret=private")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/prefix" + agentrouter.ProfilePath:
			if posts.Load() == 2 {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":17,"quota":500000}}`)
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	a := f.agentAccount(t, "member")
	if r := runOne(t, f.Runner, a); r.State != "confirmed" {
		t.Fatal(r)
	}
	f.clock.Add(86400)
	ctx := t.Context()
	items, err := f.manual(ctx, "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A v0.1.1 run could fail its log precheck before registering any submission.
	if _, err := f.DB.ExecContext(ctx, "UPDATE runs SET state='failed',reason='redirect' WHERE id=?", items[0].id); err != nil {
		t.Fatal(err)
	}
	run := runOne(t, f.Runner, a)
	if run.State != "confirmed" || run.Reason != "login_receipt" || !run.SubmitAttempted || run.NewlySigned || run.RewardValue != nil {
		t.Fatal(run)
	}
	history, err := f.History(ctx, "", "", "", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var sawRedirect bool
	for _, a := range history[0].Attempts {
		if a.Endpoint == agentrouter.LogPath {
			sawRedirect = a.Step == "verify" && a.Code == "redirect" && a.HTTP != nil && *a.HTTP == 301 && strings.Contains(a.Detail, "登录页") && !strings.Contains(a.Detail, "private")
		}
	}
	balance, err := service.CachedBalance(ctx, f.DB, a)
	if err != nil || !sawRedirect || balance.USD == nil || *balance.USD != "1.000000" || balance.Reason != "remote_unavailable" {
		t.Fatal(balance, history[0].Attempts, err)
	}
	runOne(t, f.Runner, a)
	if _, err := f.Verify(ctx, run.ID); err != nil || posts.Load() != 2 || logs.Load() != 2 {
		t.Fatalf("logins=%d logs=%d err=%v", posts.Load(), logs.Load(), err)
	}
}

func TestAgentRouterRateLimitAndLostReceiptWithPreviousSession(t *testing.T) {
	var stage, posts atomic.Int32
	var at atomic.Int64
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			n := posts.Add(1)
			if n == 2 {
				abortResponse(w)
				return
			}
			w.Header().Add("Set-Cookie", "session=verified; Path=/prefix")
			fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
		case "/prefix" + agentrouter.LogPath:
			if stage.Load() == 1 {
				w.Header().Set("Retry-After", "900")
				w.WriteHeader(429)
				return
			}
			if stage.Load() == 3 {
				fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"created_at":%d,"content":"每日签到成功，增加额度 ＄25.000000 额度。"}]}`, at.Load())
				return
			}
			fmt.Fprint(w, `{"success":true,"items":[]}`)
		case "/prefix" + agentrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":17}}`)
		default:
			t.Error("unexpected request")
		}
	})
	a := f.agentAccount(t, "member")
	runOne(t, f.Runner, a)
	f.clock.Add(86400)
	stage.Store(1)
	run := runOne(t, f.Runner, a)
	if run.State != "verifying" || run.version == nil || run.NextTry == nil || *run.NextTry != f.Now().Unix()+900 || posts.Load() != 2 {
		t.Fatal(run)
	}
	stage.Store(2)
	runOne(t, f.Runner, a)
	if posts.Load() != 2 {
		t.Fatal("ignored Retry-After")
	}
	at.Store(f.clock.Add(900))
	run = runOne(t, f.Runner, a)
	if run.State != "verifying" || run.NextTry == nil || *run.NextTry != at.Load()+300 || run.version == nil || posts.Load() != 2 {
		t.Fatal(run)
	}
	stage.Store(3)
	f.clock.Add(300)
	run = runOne(t, f.Runner, a)
	if run.State != "confirmed" || run.Reason != "checkin_log" || posts.Load() != 2 || run.NewlySigned || run.Reward != nil || run.RewardValue == nil || *run.RewardValue != "25.000000" || run.RewardSource != "log_usd" {
		t.Fatal(run)
	}
}

func TestAgentRouterPathScopedCookieAndDeletion(t *testing.T) {
	var expire atomic.Bool
	var posts, profiles, logGets atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			w.Header().Add("Set-Cookie", "session=profile-only; HttpOnly")
			fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
		case "/prefix" + agentrouter.ProfilePath:
			profiles.Add(1)
			if c, err := r.Cookie("session"); err != nil || c.Value != "profile-only" {
				t.Error("profile lost its path-scoped session")
			}
			if expire.Load() {
				w.Header().Add("Set-Cookie", "session=gone; Max-Age=0")
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":17,"quota":0}}`)
		case "/prefix" + agentrouter.LogPath:
			logGets.Add(1)
			t.Error("sent profile cookie to logs")
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
		default:
			t.Error("unexpected request")
		}
	})
	a := f.agentAccount(t, "member")
	run := runOne(t, f.Runner, a)
	b, err := service.CachedBalance(t.Context(), f.DB, a)
	if run.State != "confirmed" || err != nil || b.USD == nil || *b.USD != "0.000000" || posts.Load() != 1 || logGets.Load() != 0 {
		t.Fatal(run, b, err)
	}
	expire.Store(true)
	for range 2 {
		preview, err := f.TestAccount(t.Context(), a.ID)
		if err != nil || preview.Status != "session_expired" || preview.SessionValid {
			t.Fatal(preview, err)
		}
	}
	if profiles.Load() != 2 || posts.Load() != 1 {
		t.Fatal(profiles.Load(), posts.Load())
	}
}
