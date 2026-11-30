package checkin

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"signplex/internal/anyrouter"
)

func TestAnyRouterChallengeDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, step, kind, body string
		httpStatus                       int
	}{
		{"profile header", anyrouter.ProfilePath, "status", "cloudflare", "", 200},
		{"profile HTML", anyrouter.ProfilePath, "status", "acw_sc__v2", "<html>acw_sc__v2 unsupported</html>", 200},
		{"status HTML", anyrouter.CheckinPath, "status", "turnstile", "<html>Turnstile</html>", 403},
		{"status error", anyrouter.CheckinPath, "status", "turnstile", `{"success":false,"message_key":"Turnstile token is empty"}`, 200},
		{"submission HTML", anyrouter.CheckinPath, "submit", "captcha", "<html>CAPTCHA</html>", 200},
		{"verification HTML", anyrouter.CheckinPath, "verify", "cloudflare", "<html>cf-chl-test</html>", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/prefix")
				if r.Method == "POST" {
					posts.Add(1)
				}
				target := path == tc.endpoint
				switch tc.step {
				case "submit":
					target = target && r.Method == "POST"
				case "verify":
					target = target && r.Method == "GET" && posts.Load() > 0
				default:
					target = target && r.Method == "GET"
				}
				if target {
					if tc.body == "" {
						w.Header().Set("Cf-Mitigated", "challenge")
					}
					w.WriteHeader(tc.httpStatus)
					fmt.Fprint(w, tc.body)
					return
				}
				switch path {
				case anyrouter.ProfilePath:
					fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
				case anyrouter.CheckinPath:
					if r.Method == "GET" {
						status(w, false)
					} else {
						receipt(w, today, 42)
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			})
			a := f.tokenAccount(t)
			preview, err := f.TestAccount(t.Context(), a.ID)
			if err != nil || posts.Load() != 0 {
				t.Fatal(preview, err)
			}
			expectedState := "needs_action"
			var wantPosts int32
			if tc.step == "status" {
				if preview.Status != "interaction_required" || preview.Endpoint != tc.endpoint || preview.Challenge != tc.kind || preview.HTTP != tc.httpStatus {
					t.Fatal(preview)
				}
			} else {
				expectedState, wantPosts = "unknown", 1
				if preview.Status != "ready" || preview.Challenge != "" {
					t.Fatal(preview)
				}
			}
			run := runOne(t, f.Runner, a)
			if run.State != expectedState || run.Reason != "interaction_required" || run.SubmitAttempted != (wantPosts > 0) || posts.Load() != wantPosts {
				t.Fatal(run, posts.Load())
			}
			history, err := f.History(t.Context(), "", "", "", run.ID)
			if err != nil || len(history) != 1 || len(history[0].Attempts) == 0 {
				t.Fatal(history, err)
			}
			attempts := history[0].Attempts
			last := attempts[len(attempts)-1]
			if last.Step != tc.step || last.Endpoint != tc.endpoint || last.Code != "interaction_required" || last.Challenge != tc.kind || last.HTTP == nil || *last.HTTP != tc.httpStatus {
				t.Fatal(last)
			}
			runOne(t, f.Runner, a)
			if posts.Load() != wantPosts {
				t.Fatal("challenge triggered another submission")
			}
		})
	}
}
