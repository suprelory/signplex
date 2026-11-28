package checkin

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/anyrouter"
	"signplex/internal/service"
)

func TestAnyRouterProtectionPrecedesAPIAndRecordsFailure(t *testing.T) {
	for _, mode := range []string{"ready", "blocked", "credential changed"} {
		t.Run(mode, func(t *testing.T) {
			var login, profiles, posts atomic.Int32
			var f *fixture
			var a service.Account
			f = setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/prefix") {
				case anyrouter.ProtectionPath:
					if r.Method != "GET" || r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" || r.Header.Get("Authorization") != "" {
						t.Error("private identity on protection request")
					}
					value := fmt.Sprintf("shield-%d", login.Add(1))
					http.SetCookie(w, &http.Cookie{Name: "acw_tc", Value: value, Path: "/"})
					if mode == "blocked" {
						fmt.Fprint(w, "<html>acw_sc__v2 unsupported</html>")
						return
					}
					if mode == "credential changed" {
						if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Cookie: "session=replacement"}); err != nil {
							t.Error(err)
						}
					}
					fmt.Fprint(w, "<html>Login</html>")
				case anyrouter.ProfilePath, anyrouter.SignInPath:
					shield, e := r.Cookie("acw_tc")
					auth, ae := r.Cookie("session")
					if e != nil || shield.Value != fmt.Sprintf("shield-%d", login.Load()) || ae != nil || auth.Value != "original" || r.Header.Get("New-Api-User") != "9" {
						t.Error("missing current protection cookie, account cookie or user ID")
					}
					if r.Method == "POST" {
						posts.Add(1)
						fmt.Fprint(w, `{"success":true,"message":"签到成功"}`)
					} else {
						profiles.Add(1)
						fmt.Fprint(w, `{"success":true,"data":{"id":9}}`)
					}
				default:
					t.Error("unexpected endpoint")
				}
			})
			kind := anyrouter.Kind
			var err error
			f.site, err = f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: &kind})
			if err != nil {
				t.Fatal(err)
			}
			a = f.cookieAccount(t, "member", "session=original", 9)
			tasks := installVerification(t, f, false, nil)
			result, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || posts.Load() != 0 || tasks.Load() != 0 {
				t.Fatal(result, err)
			}
			if mode == "ready" && (!result.SessionValid || profiles.Load() != 1) {
				t.Fatal(result)
			}
			if mode == "blocked" && (result.Status != "interaction_required" || result.Endpoint != anyrouter.ProtectionPath || result.Challenge != "acw_sc__v2" || result.HTTP != 200) {
				t.Fatal(result)
			}
			if mode == "credential changed" && result.Status != "credential_changed" {
				t.Fatal(result)
			}
			run := runOne(t, f.Runner, a)
			if mode == "ready" {
				if !run.Complete() || posts.Load() != 1 || login.Load() != 2 || profiles.Load() != 3 {
					t.Fatal(run)
				}
				runOne(t, f.Runner, a)
				if login.Load() != 2 || posts.Load() != 1 {
					t.Fatal("repeated completed operation")
				}
			} else if run.SubmitAttempted || posts.Load() != 0 || profiles.Load() != 0 {
				t.Fatal("API called after protection or credential failure", run)
			}
			history, err := f.History(t.Context(), "", "", "", run.ID)
			if err != nil || len(history) != 1 || len(history[0].Attempts) == 0 {
				t.Fatal(history, err)
			}
			first := history[0].Attempts[0]
			if first.Endpoint != anyrouter.ProtectionPath || first.Method != "GET" {
				t.Fatal(first)
			}
			if mode == "blocked" && (first.Code != "interaction_required" || first.Challenge != "acw_sc__v2") {
				t.Fatal(first)
			}
			if mode == "ready" && first.Code != "protection_ready" {
				t.Fatal(first)
			}
			if tasks.Load() != 0 {
				t.Fatal("protection GET invoked paid verification")
			}
		})
	}
}
