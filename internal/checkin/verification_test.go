package checkin

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
	"signplex/internal/sub2api"
	"signplex/internal/verification"
	"signplex/internal/verification/verificationtest"
)

type verificationTransport func(*http.Request) (*http.Response, error)

func (f verificationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func installVerification(t *testing.T, f *fixture, fallback bool, hook func(*http.Request)) *atomic.Int32 {
	t.Helper()
	verificationtest.Install(t, f.DB)
	for _, p := range []string{verificationtest.PigeonW, verificationtest.SolverQ} {
		if _, err := f.SaveVerificationPlatform(t.Context(), p, service.PlatformInput{Enabled: new(true), APIKey: new("platform-secret-" + p)}); err != nil {
			t.Fatal(err)
		}
	}
	creates := new(atomic.Int32)
	f.Verification = &verification.TaskClient{PollInterval: time.Millisecond, Transport: verificationTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" {
			t.Error("site credentials leaked to platform")
		}
		if hook != nil {
			hook(r)
		}
		body := `{"errorId":0,"status":"ready","solution":{"token":"verification-secret-token","userAgent":"solved-UA"}}`
		if r.URL.Path == "/turnstile" || r.URL.Path == "/createTask" {
			creates.Add(1)
			body = `{"errorId":0,"taskId":"private-task-id"}`
		}
		if fallback && r.URL.Host == "cloudflare.pigeonw.com" {
			body = `{"errorId":1,"errorCode":"ERROR_ZERO_BALANCE"}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	return creates
}

func TestNewAPIVerificationBeforeSubmitAndReactiveFallback(t *testing.T) {
	for _, advertised := range []bool{true, false} {
		t.Run(fmt.Sprint(advertised), func(t *testing.T) {
			var posts, balances atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					fmt.Fprintf(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":%t,"turnstile_site_key":"0x4-test","quota_per_unit":500000}}`, advertised)
				case r.Method == "POST":
					posts.Add(1)
					if r.URL.Query().Get("turnstile") != "verification-secret-token" {
						fmt.Fprint(w, `{"success":false,"message":"Turnstile token is empty"}`)
						return
					}
					if r.UserAgent() != "solved-UA" || r.Header.Get("Authorization") != "Bearer account-secret" {
						t.Error("lost token-bound UA or account credentials")
					}
					receipt(w, today, 500000)
				case r.URL.Path == "/prefix/api/user/self":
					balances.Add(1)
					if r.URL.Query().Has("turnstile") || r.UserAgent() == "solved-UA" {
						t.Error("proof escaped submission")
					}
					fmt.Fprint(w, `{"success":true,"data":{"quota":1000000}}`)
				default:
					status(w, false)
				}
			})
			creates := installVerification(t, f, true, nil)
			a := f.account(t, "member", "account-secret")
			r := runOne(t, f.Runner, a)
			wantPosts := int32(1)
			if !advertised {
				wantPosts = 2
			}
			if r.State != "signed" || creates.Load() != 2 || posts.Load() != wantPosts || balances.Load() != 1 {
				t.Fatal(r, creates.Load(), posts.Load(), balances.Load())
			}
			h, err := f.History(t.Context(), "", "", "", r.ID)
			if err != nil || len(h[0].VerificationTasks) != 2 || h[0].VerificationTasks[0].Code != "insufficient_balance" || h[0].VerificationTasks[1].Code != "ok" {
				t.Fatal(h, err)
			}
			raw, _ := json.Marshal(h)
			if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "private-task-id") {
				t.Fatal("verification credentials leaked in history")
			}
			runOne(t, f.Runner, a)
			if creates.Load() != 2 || posts.Load() != wantPosts {
				t.Fatal("repeated completed check-in")
			}
		})
	}
}

func TestVerificationSkippedWhenAlreadySignedOrReadOnly(t *testing.T) {
	for _, checked := range []bool{true, false} {
		f := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/prefix/api/status":
				flags(w, true, true)
			case r.Method == "GET":
				fmt.Fprintf(w, `{"success":true,"data":{"checked_in":%t}}`, checked)
			default:
				t.Error("unexpected write")
			}
		})
		a := f.account(t, "member", "account-secret")
		// First leave a manual task when no provider is enabled.
		r := runOne(t, f.Runner, a)
		creates := installVerification(t, f, false, nil)
		if _, err := f.Verify(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.TestAccount(t.Context(), a.ID); err != nil {
			t.Fatal(err)
		}
		if checked {
			runOne(t, f.Runner, a)
		}
		if creates.Load() != 0 {
			t.Fatal("read-only operation created a paid task")
		}
	}
}

func TestVerificationLeaseConfigurationAndDayFences(t *testing.T) {
	for _, mode := range []string{"long task", "disabled", "disabled failure", "key rotated", "address", "midnight", "concurrent claim"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":true,"turnstile_site_key":"0x4-test"}}`)
				case r.Method == "POST":
					posts.Add(1)
					receipt(w, today, 0)
				case r.URL.Path == "/prefix/api/user/self":
					fmt.Fprint(w, `{"success":true,"data":{"quota":0}}`)
				default:
					status(w, false)
				}
			})
			a := f.account(t, "member", "token")
			if mode == "midnight" {
				f.clock.Store(time.Date(2026, 11, 27, 23, 59, 40, 0, time.UTC).Unix())
			}
			creates := installVerification(t, f, mode == "disabled failure", func(r *http.Request) {
				switch mode {
				case "disabled", "disabled failure":
					if _, err := f.SaveVerificationPlatform(t.Context(), "pigeonw", service.PlatformInput{Enabled: new(false)}); err != nil {
						t.Fatal(err)
					}
				case "key rotated":
					if _, err := f.SaveVerificationPlatform(t.Context(), "pigeonw", service.PlatformInput{APIKey: new("changed-secret")}); err != nil {
						t.Fatal(err)
					}
				case "address":
					if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{URL: new("https://moved.invalid")}); err != nil {
						t.Fatal(err)
					}
				case "midnight":
					f.clock.Add(15)
				case "long task":
					f.clock.Add(50)
				case "concurrent claim":
					other := runOne(t, f.Runner, a)
					if other.State != "checking" {
						t.Error("lease was lost", other.State)
					}
				}
			})
			r := runOne(t, f.Runner, a)
			if mode == "long task" || mode == "concurrent claim" {
				if r.State != "signed" || posts.Load() != 1 {
					t.Fatal("long task lost its lease", r, posts.Load())
				}
			} else if posts.Load() != 0 || r.Complete() {
				t.Fatal("submitted after changed configuration/date", r)
			}
			if mode == "address" && r.Reason != "verification_config_changed" {
				t.Fatal("continued verification for the old site address", r)
			}
			if mode == "midnight" && r.State != "expired" {
				t.Fatal("midnight did not expire the task", r)
			}
			if creates.Load() != 1 {
				t.Fatal("unexpected fallback or duplicate task", creates.Load())
			}
		})
	}
}

func TestRouterTurnstileSubmission(t *testing.T) {
	for _, kind := range []string{"anyrouter", "agentrouter"} {
		t.Run(kind, func(t *testing.T) {
			var posts atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					fmt.Fprint(w, `{"success":true,"data":{"turnstile_site_key":"0x4-test"}}`)
				case r.Method == "POST":
					posts.Add(1)
					if r.URL.Query().Get("turnstile") != "verification-secret-token" {
						fmt.Fprint(w, `{"success":false,"message":"Turnstile token is empty"}`)
						return
					}
					if r.UserAgent() != "solved-UA" {
						t.Error("wrong UA")
					}
					if kind == "agentrouter" {
						fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
					} else {
						receipt(w, today, 42)
					}
				case kind == "anyrouter" && r.URL.Path == "/prefix/api/user/checkin":
					if posts.Load() >= 2 {
						status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
					} else {
						status(w, false)
					}
				case kind == "anyrouter":
					fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
				default:
					fmt.Fprint(w, `{"success":true,"data":{"id":42,"quota":100,"used_quota":0}}`)
				}
			}
			var f *fixture
			var a service.Account
			if kind == "anyrouter" {
				f = routerFixture(t, handler)
				a = f.tokenAccount(t)
			} else {
				f = agentFixture(t, handler)
				a = f.agentAccount(t, "member")
			}
			creates := installVerification(t, f, false, nil)
			r := runOne(t, f.Runner, a)
			if !r.Complete() || posts.Load() != 2 || creates.Load() != 1 {
				t.Fatal(r, posts.Load(), creates.Load())
			}
			if kind == "anyrouter" && (r.RewardSource != quotaUSD || r.RewardValue == nil || *r.RewardValue != "0.000084") {
				t.Fatal(r)
			}
			if kind == "agentrouter" && r.RewardValue != nil {
				t.Fatal(r)
			}
			runOne(t, f.Runner, a)
			if posts.Load() != 2 {
				t.Fatal("repeated check-in")
			}
		})
	}
}

func TestSub2APICustomTurnstileBeforeSubmit(t *testing.T) {
	for _, location := range []string{"json", "query"} {
		t.Run(location, func(t *testing.T) {
			var signed atomic.Bool
			var posts atomic.Int32
			f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix/state":
					fmt.Fprintf(w, `{"code":0,"data":{"checked":%t}}`, signed.Load())
				case "/prefix/claim":
					posts.Add(1)
					value := r.URL.Query().Get("custom_token")
					if location == "json" {
						var b map[string]string
						if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
							t.Error(err)
						}
						value = b["custom_token"]
					}
					if value != "verification-secret-token" || r.Header.Get("Authorization") != "Bearer account-secret" {
						t.Error("wrong custom token contract")
					}
					signed.Store(true)
					fmt.Fprint(w, `{"code":0,"data":{"reward":"verification-secret-token"}}`)
				default:
					fmt.Fprint(w, `{"code":0,"data":{"id":42,"balance":1}}`)
				}
			}, sub2api.Config{StatusPath: "/state", SubmitPath: "/claim", StatusRule: sub2api.StatusRule{Field: "data.checked"}, RewardField: "data.reward", Turnstile: &sub2api.TurnstileConfig{SiteKey: "0x4-test", TokenLocation: location, TokenField: "custom_token"}})
			a := f.panelAccount(t, "member", service.AccountTokens{AuthToken: "account-secret"})
			creates := installVerification(t, f, false, nil)
			r := runOne(t, f.Runner, a)
			if r.State != "signed" || posts.Load() != 1 || creates.Load() != 1 || r.RewardValue != nil {
				t.Fatal(r, posts.Load(), creates.Load())
			}
		})
	}
}

func TestSub2APIVerificationUsesRefreshedSession(t *testing.T) {
	var signed atomic.Bool
	f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/state":
			fmt.Fprintf(w, `{"code":0,"data":{"checked":%t}}`, signed.Load())
		case "/prefix/claim":
			if r.Header.Get("Authorization") != "Bearer renewed-access" {
				t.Error("submitted with the session from before solving")
			}
			signed.Store(true)
			fmt.Fprint(w, `{"code":0}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":{"id":42,"balance":0}}`)
		}
	}, sub2api.Config{StatusPath: "/state", SubmitPath: "/claim", StatusRule: sub2api.StatusRule{Field: "data.checked"}, Turnstile: &sub2api.TurnstileConfig{SiteKey: "0x4-test"}})
	a := f.panelAccount(t, "member", service.AccountTokens{AuthToken: "old-access"})
	installVerification(t, f, false, func(r *http.Request) {
		if r.URL.Path != "/turnstile" {
			return
		}
		// Model the background refresher publishing a new access-token revision.
		box := f.Vault.Seal(f.site.ID, a.ID, "renewed-access")
		if _, err := f.DB.Exec("UPDATE accounts SET token_box=? WHERE id=?", box, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.DB.Exec("UPDATE sub2api_sessions SET revision=revision+1 WHERE account_id=?", a.ID); err != nil {
			t.Fatal(err)
		}
	})
	r := runOne(t, f.Runner, a)
	if r.State != "signed" {
		t.Fatal(r)
	}
}

func TestVerificationNeverRetriesAmbiguousSubmission(t *testing.T) {
	for _, body := range []string{`<html><div class="cf-turnstile"></div></html>`, `{"success":false,"message":"Turnstile token is empty","data":{"checked_in":true}}`} {
		var posts atomic.Int32
		f := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/prefix/api/status":
				flags(w, true, false)
			case r.Method == "POST":
				posts.Add(1)
				fmt.Fprint(w, body)
			default:
				status(w, false)
			}
		})
		creates := installVerification(t, f, false, nil)
		a := f.account(t, "member", "token")
		r := runOne(t, f.Runner, a)
		if r.State != "unknown" || !r.SubmitAttempted {
			t.Fatal(r)
		}
		runOne(t, f.Runner, a)
		if posts.Load() != 1 || creates.Load() != 0 {
			t.Fatal("retried an uncertain write")
		}
	}
}

func TestVerificationFailureAndMissingKeyNeverSubmit(t *testing.T) {
	for _, missing := range []bool{true, false} {
		f := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/prefix/api/status":
				key := "0x4-test"
				if missing {
					key = ""
				}
				fmt.Fprintf(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":true,"turnstile_site_key":%q}}`, key)
			case r.Method == "POST":
				t.Error("submitted without a solved token")
			default:
				status(w, false)
			}
		})
		creates := installVerification(t, f, true, nil)
		if _, err := f.SaveVerificationPlatform(t.Context(), "solverq", service.PlatformInput{Enabled: new(false)}); err != nil {
			t.Fatal(err)
		}
		a := f.account(t, "member", "token")
		r := runOne(t, f.Runner, a)
		want, count := "verification_failed", int32(1)
		if missing {
			want, count = "turnstile_sitekey_missing", 0
		}
		if r.State != "needs_action" || r.Reason != want || r.Challenge != "turnstile" || r.SubmitAttempted || creates.Load() != count {
			t.Fatal(r, creates.Load())
		}
	}
}

func TestRejectedSolvedTokenDoesNotCreateMoreTasks(t *testing.T) {
	for _, kind := range []string{"new-api", "anyrouter", "agentrouter"} {
		t.Run(kind, func(t *testing.T) {
			var posts atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"turnstile_site_key":"0x4-test"}}`)
				case r.Method == "POST":
					posts.Add(1)
					fmt.Fprint(w, `{"success":false,"message":"Turnstile verification failed"}`)
				case r.URL.Path == "/prefix/api/user/self":
					id := 42
					if kind == "anyrouter" {
						id = 71
					}
					fmt.Fprintf(w, `{"success":true,"data":{"id":%d}}`, id)
				default:
					status(w, false)
				}
			}
			var f *fixture
			var a service.Account
			switch kind {
			case "anyrouter":
				f = routerFixture(t, handler)
				a = f.tokenAccount(t)
			case "agentrouter":
				f = agentFixture(t, handler)
				a = f.agentAccount(t, "member")
			default:
				f = setup(t, handler)
				a = f.account(t, "member", "token")
			}
			creates := installVerification(t, f, false, nil)
			r := runOne(t, f.Runner, a)
			if r.State != "needs_action" || r.SubmitAttempted || posts.Load() != 2 || creates.Load() != 1 {
				t.Fatal("unbounded verification retry", r, posts.Load(), creates.Load())
			}
		})
	}
}

func TestInterruptedVerificationRequiresManualRetry(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("interrupted task reached upstream") })
	logs := captureLogs(f, slog.LevelWarn)
	a := f.account(t, "member", "token")
	res, err := f.DB.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at,lease_id,lease_until) VALUES(?,?,'UTC','scheduled','checking',0,0,'dead',0)`, a.ID, today)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := f.DB.Exec("INSERT INTO verification_tasks(run_id,provider,platform_name,started_at) VALUES(?,'pigeonw','PigeonW',0)", id); err != nil {
		t.Fatal(err)
	}
	creates := installVerification(t, f, false, nil)
	r, err := f.process(t.Context(), id, "auto", &probeCache{}, nil)
	if err != nil || r.State != "needs_action" || r.Reason != "verification_interrupted" || creates.Load() != 0 {
		t.Fatal(r, err)
	}
	if _, err := f.process(t.Context(), id, "auto", &probeCache{}, nil); err != nil {
		t.Fatal(err)
	}
	if rows := readLogs(t, logs); len(rows) != 1 || rows[0]["operation"] != "recovery" || rows[0]["reason"] != r.Reason || rows[0]["run_id"] != float64(id) {
		t.Fatal(rows)
	}
	h, err := f.History(t.Context(), "", "", "", id)
	if err != nil || h[0].VerificationTasks[0].Code != "interrupted" {
		t.Fatal(h, err)
	}
}

func TestAnyRouterProfileVerificationUsesGETThenSigns(t *testing.T) {
	var gets, posts atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			fmt.Fprint(w, `{"success":true,"data":{"turnstile_site_key":"0x4-test"}}`)
		case "/prefix/api/user/self":
			gets.Add(1)
			if posts.Load() == 0 && r.URL.Query().Get("turnstile") != "verification-secret-token" {
				fmt.Fprint(w, `{"success":false,"message":"Turnstile token is empty"}`)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":71,"quota":1000,"used_quota":0}}`)
		case "/prefix/api/user/checkin":
			if r.Method == "GET" {
				if posts.Load() > 0 {
					status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 42})
				} else {
					status(w, false)
				}
				return
			}
			if r.Method != "POST" || r.URL.Query().Has("turnstile") {
				t.Error("read token escaped to submission")
			}
			posts.Add(1)
			receipt(w, today, 42)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.tokenAccount(t)
	creates := installVerification(t, f, false, nil)
	r := runOne(t, f.Runner, a)
	if r.State != "signed" || gets.Load() != 3 || posts.Load() != 1 || creates.Load() != 1 {
		t.Fatal(r, gets.Load(), posts.Load(), creates.Load())
	}
}

func TestCloudflareSolverFirstWithHostedFallback(t *testing.T) {
	for _, mode := range []string{"solved", "unsolvable", "address changed"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/prefix/api/status":
					fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":true,"turnstile_site_key":"0x4-test"}}`)
				case r.Method == "POST":
					posts.Add(1)
					if r.URL.Query().Get("turnstile") != "verification-secret-token" {
						t.Error("submitted without the solved token")
					}
					receipt(w, today, 0)
				case r.URL.Path == "/prefix/api/user/self":
					fmt.Fprint(w, `{"success":true,"data":{"quota":0}}`)
				default:
					status(w, false)
				}
			})
			ctx := t.Context()
			verificationtest.Install(t, f.DB)
			if _, err := f.SaveVerificationPlatform(ctx, verificationtest.CloudflareSolver, service.PlatformInput{
				Enabled: new(true), BaseURL: new("http://solver.internal:3000/prefix/"), APIKey: new("platform-secret-solver"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.SaveVerificationPlatform(ctx, verificationtest.PigeonW, service.PlatformInput{Enabled: new(true), APIKey: new("platform-secret-pigeonw")}); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var created []string
			f.Verification = &verification.TaskClient{PollInterval: time.Millisecond, Transport: verificationTransport(func(r *http.Request) (*http.Response, error) {
				solver := r.URL.Host == "solver.internal:3000"
				if solver && (!strings.HasPrefix(r.URL.Path, "/prefix/") || r.Header.Get("Authorization") != "Bearer platform-secret-solver") {
					t.Error("wrong Cloudflare Solver request", r.URL.Path)
				}
				body := `{"errorId":0,"status":"ready","solution":{"token":"verification-secret-token"}}`
				if strings.HasSuffix(r.URL.Path, "/turnstile") {
					mu.Lock()
					created = append(created, r.URL.Host)
					mu.Unlock()
					body = `{"errorId":0,"taskId":"private-task-id"}`
					if solver && mode == "address changed" {
						if _, err := f.SaveVerificationPlatform(ctx, verificationtest.CloudflareSolver, service.PlatformInput{BaseURL: new("http://moved.internal:3000"), APIKey: new("replacement-key")}); err != nil {
							t.Error(err)
						}
					}
				} else if solver && mode == "unsolvable" {
					body = `{"errorId":1,"errorCode":"ERROR_CAPTCHA_UNSOLVABLE","errorDescription":"private"}`
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			a := f.account(t, "member", "account-secret")
			r := runOne(t, f.Runner, a)
			h, err := f.History(ctx, "", "", "", r.ID)
			if err != nil {
				t.Fatal(err)
			}
			var tasks []string
			for _, task := range h[0].VerificationTasks {
				tasks = append(tasks, task.Provider+":"+task.Code)
			}
			want := map[string][]string{
				"solved":          {"cloudflare-solver:ok"},
				"unsolvable":      {"cloudflare-solver:unsolvable", "pigeonw:ok"},
				"address changed": {"cloudflare-solver:config_changed"},
			}[mode]
			wantPosts := int32(1)
			if mode == "address changed" {
				wantPosts = 0
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(tasks, want) || len(created) != len(want) || posts.Load() != wantPosts ||
				(mode == "address changed") != (r.Reason == "verification_config_changed") {
				t.Fatal(r, tasks, created, posts.Load())
			}
			raw, _ := json.Marshal(h)
			if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "private-task-id") {
				t.Fatal("verification credentials leaked in history")
			}
		})
	}
}
