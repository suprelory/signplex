package checkin

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/agentrouter"
	"signplex/internal/outbound"
)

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
				fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"created_at":%d,"content":"签到成功"}]}`, at.Load())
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
	if run.State != "pending" || run.version != nil || run.NextTry == nil || *run.NextTry != f.Now().Unix()+900 || posts.Load() != 1 {
		t.Fatal(run)
	}
	stage.Store(2)
	runOne(t, f.Runner, a)
	if posts.Load() != 1 {
		t.Fatal("ignored Retry-After")
	}
	at.Store(f.clock.Add(900))
	run = runOne(t, f.Runner, a)
	if run.State != "verifying" || run.NextTry == nil || *run.NextTry != at.Load()+60 || run.version == nil || posts.Load() != 2 {
		t.Fatal(run)
	}
	stage.Store(3)
	f.clock.Add(60)
	run = runOne(t, f.Runner, a)
	if run.State != "confirmed" || run.Reason != "checkin_log" || posts.Load() != 2 || run.NewlySigned || run.Reward != nil {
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
	b, err := f.AgentBalance(t.Context(), f.site, a, outbound.Route{})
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
	if profiles.Load() != 3 || posts.Load() != 1 {
		t.Fatal(profiles.Load(), posts.Load())
	}
}
