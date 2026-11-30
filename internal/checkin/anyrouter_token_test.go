package checkin

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/service"
	"signplex/internal/store"
)

func (f *fixture) tokenAccount(t *testing.T) service.Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, "member", "", 71, "", service.AccountTokens{AccessToken: new("test-access-token")})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAnyRouterTokenRecoveryUsesSavedMonth(t *testing.T) {
	const day = "2026-11-30"
	var posts, reads atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-access-token" || r.Header.Get("New-Api-User") != "71" {
			t.Error("missing account identity")
		}
		switch r.URL.Path {
		case "/prefix/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
		case "/prefix/api/user/checkin":
			if r.Method == "POST" {
				posts.Add(1)
				abortResponse(w)
				return
			}
			if r.URL.Query().Get("month") != "2026-11" {
				t.Error("queried a different month")
			}
			switch reads.Add(1) {
			case 1:
				status(w, false)
			case 2:
				w.WriteHeader(503)
			default:
				status(w, false, map[string]any{"checkin_date": day, "quota_awarded": 42})
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	late, _ := time.Parse(time.RFC3339, day+"T23:59:55Z")
	f.clock.Store(late.Unix())
	a := f.tokenAccount(t)
	first := runOne(t, f.Runner, a)
	if first.State != "verifying" || first.NextTry == nil || first.ReceiptOnly || !first.SubmitAttempted || posts.Load() != 1 {
		t.Fatal(first)
	}
	if err := f.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	db.Now = f.Now
	config := service.Config{Store: db}
	w := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
	if _, err := w.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: new("Asia/Tokyo")}); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(61)
	batch, err := w.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 {
		t.Fatal(batch, err)
	}
	run := batch.Accounts[0]
	if run.State != "confirmed" || run.Day != day || run.ReceiptOnly || run.RewardSource != quotaUSD || run.RewardValue == nil || *run.RewardValue != "0.000084" || posts.Load() != 1 || reads.Load() != 3 {
		t.Fatal(run, posts.Load(), reads.Load())
	}
}

func TestAnyRouterTokenVerifyBeforeSubmission(t *testing.T) {
	var posts, reads atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			t.Error("read-only verification submitted check-in")
			return
		}
		switch r.URL.Path {
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
		case "/prefix/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
		case "/prefix/api/user/checkin":
			reads.Add(1)
			status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.tokenAccount(t)
	items, err := f.manual(t.Context(), "", a.ID)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	run, err := f.Verify(t.Context(), items[0].id)
	if err != nil || run.State != "already_signed" || run.ReceiptOnly || run.RewardSource != quotaUSD || run.RewardValue == nil || *run.RewardValue != "0.000084" || posts.Load() != 0 || reads.Load() != 1 {
		t.Fatal(run, err)
	}
}

func TestAnyRouterTokenWrongReceiptDayIsNotAccepted(t *testing.T) {
	var posts atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
		case "/prefix/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
		case "/prefix/api/user/checkin":
			if r.Method == "POST" {
				posts.Add(1)
				receipt(w, "2026-11-26", 999)
			} else if posts.Load() == 0 {
				status(w, false)
			} else {
				status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	// The initial status must be unsigned; afterwards only the dated status
	// record can establish completion, never the mismatched receipt's reward.
	a := f.tokenAccount(t)
	run := runOne(t, f.Runner, a)
	if run.State != "confirmed" || run.RewardSource != quotaUSD || run.RewardValue == nil || *run.RewardValue != "0.000084" || posts.Load() != 1 {
		t.Fatal(run)
	}
}

func TestAnyRouterTokenStatusTurnstileUsesMonthlyTarget(t *testing.T) {
	var posts, reads atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"turnstile_site_key":"0x4-test"}}`)
		case "/prefix/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
		case "/prefix/api/user/checkin":
			if r.Method == "POST" {
				if r.URL.Query().Has("turnstile") {
					t.Error("status token escaped to submission")
				}
				posts.Add(1)
				receipt(w, today, 42)
				return
			}
			reads.Add(1)
			if r.URL.Query().Get("month") != "2026-11" {
				t.Error("lost month query")
			}
			if posts.Load() == 0 {
				if r.URL.Query().Get("turnstile") != "verification-secret-token" {
					fmt.Fprint(w, `{"success":false,"message":"Turnstile token is empty"}`)
					return
				}
				status(w, false)
			} else {
				status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.tokenAccount(t)
	creates := installVerification(t, f, false, nil)
	run := runOne(t, f.Runner, a)
	if run.State != "signed" || posts.Load() != 1 || reads.Load() != 3 || creates.Load() != 1 {
		t.Fatal(run, posts.Load(), reads.Load(), creates.Load())
	}
}
