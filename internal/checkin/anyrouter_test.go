package checkin

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/anyrouter"
	"signplex/internal/service"
)

func routerFixture(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	f := setup(t, handler)
	site, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: new(anyrouter.Kind)})
	if err != nil {
		t.Fatal(err)
	}
	f.site = site
	return f
}

func TestAnyRouterSubmissionFailureNeverTriesAnotherPath(t *testing.T) {
	for _, code := range []int{404, 405, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var posts atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix/api/user/self":
					fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
				case "/prefix/api/user/checkin":
					if r.Method == "POST" {
						posts.Add(1)
						w.WriteHeader(code)
					} else {
						status(w, false)
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			})
			a := f.tokenAccount(t)
			run := runOne(t, f.Runner, a)
			if run.State != "verifying" || !run.SubmitAttempted || run.NextTry == nil || posts.Load() != 1 {
				t.Fatal(run, posts.Load())
			}
			for range 2 {
				f.clock.Store(*run.NextTry)
				run = runOne(t, f.Runner, a)
			}
			if run.State != "unknown" || run.Reason != "no_record" || posts.Load() != 1 {
				t.Fatal(run, posts.Load())
			}
		})
	}
}

func TestAnyRouterStatusGateAndRetryAfter(t *testing.T) {
	var posts, reads atomic.Int32
	var valid atomic.Bool
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
		case "/prefix/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
		case "/prefix/api/user/checkin":
			if r.Method == "POST" {
				posts.Add(1)
				w.Header().Set("Retry-After", "123")
				w.WriteHeader(429)
				return
			}
			reads.Add(1)
			if !valid.Load() {
				fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":"false","records":[]}}}`)
			} else if posts.Load() == 0 {
				status(w, false)
			} else {
				status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.tokenAccount(t)
	if r := runOne(t, f.Runner, a); r.Reason != "invalid_response" || r.SubmitAttempted || posts.Load() != 0 {
		t.Fatal(r)
	}
	valid.Store(true)
	r := runOne(t, f.Runner, a)
	if r.State != "verifying" || r.Reason != "rate_limit" || r.NextTry == nil || *r.NextTry != f.Now().Unix()+123 || reads.Load() != 2 {
		t.Fatal(r)
	}
	if r = runOne(t, f.Runner, a); r.State != "verifying" || reads.Load() != 2 {
		t.Fatal(r)
	}
	f.clock.Add(123)
	if r = runOne(t, f.Runner, a); r.State != "confirmed" || posts.Load() != 1 || reads.Load() != 3 {
		t.Fatal(r)
	}
}
