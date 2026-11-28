package checkin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
	"signplex/internal/service"
	"signplex/internal/store"
)

func routerFixture(t *testing.T, handler http.HandlerFunc, rules *anyrouter.Config) *fixture {
	t.Helper()
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix"+anyrouter.ProtectionPath {
			if r.Method != "GET" || r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" || r.Header.Get("Authorization") != "" {
				t.Error("authenticated protection request")
			}
			fmt.Fprint(w, "<html>Login</html>")
			return
		}
		handler(w, r)
	})
	kind := anyrouter.Kind
	site, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Kind: &kind, AnyRouter: rules})
	if err != nil {
		t.Fatal(err)
	}
	f.site = site
	return f
}
func (f *fixture) cookieAccount(t *testing.T, name, cookie string, id int64) service.Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, name, "", id, "", service.AccountTokens{Cookie: cookie})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAnyRouterFallbackRotationRewardAndIsolation(t *testing.T) {
	var primary, fallback atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/prefix")
		if r.UserAgent() != "Cookie-Test" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected auth or User-Agent")
		}
		if path == "/api/status" {
			if r.Header.Get("Cookie") != "" || r.Header.Get("New-API-User") != "" {
				t.Error("authenticated public metadata request")
			}
			fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":1000000}}`)
			return
		}
		if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/prefix/console" {
			t.Error("incorrect origin or deployment prefix")
		}
		c, err := r.Cookie("session")
		if err != nil {
			t.Error("missing session")
			return
		}
		id := "23"
		if c.Value == "second" {
			id = "44"
		}
		switch path {
		case anyrouter.ProfilePath:
			if r.Method != "GET" {
				t.Error("profile method")
			}
			if c.Value == "imported==" {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "rotated==", Path: "/prefix/api/user"})
			}
			fmt.Fprintf(w, `{"success":true,"data":{"id":%s,"quota":750000,"used_quota":15}}`, id)
		case anyrouter.SignInPath, anyrouter.CheckinPath:
			if r.Method != "POST" || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
				t.Error("missing POST headers")
			}
			for _, h := range []string{"New-Api-User", "Veloera-User", "voapi-user", "User-id", "Rix-Api-User", "neo-api-user"} {
				if r.Header.Get(h) != id {
					t.Error("user ID crossed accounts")
				}
			}
			body, _ := io.ReadAll(r.Body)
			if path == anyrouter.SignInPath {
				primary.Add(1)
				if string(body) != "{}" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("expected empty JSON")
				}
				if id == "44" {
					w.WriteHeader(409)
					fmt.Fprint(w, `{"success":false,"error":{"message":"Already checked in today"}}`)
					return
				}
				if c.Value != "rotated==" {
					t.Error("missing profile rotation")
				}
				w.Header().Set("Allow", "GET, OPTIONS")
				w.WriteHeader(405)
				return
			}
			fallback.Add(1)
			if id != "23" || len(body) != 0 || r.Header.Get("Content-Type") != "" {
				t.Error("incorrect compatibility POST")
			}
			fmt.Fprint(w, `{"code":0,"ret":1,"success":true,"data":{"reward":0}}`)
		default:
			t.Errorf("unexpected path %s", path)
		}
	}, nil)
	ctx := t.Context()
	if _, err := f.SetUserAgent(ctx, "Cookie-Test"); err != nil {
		t.Fatal(err)
	}
	first := f.cookieAccount(t, "one", "Cookie: session=imported==", 23)
	f.cookieAccount(t, "two", "session=second", 44)
	preview, err := f.TestAccount(ctx, first.ID)
	if err != nil || !preview.SessionValid || preview.VerifiedUserID != 23 || preview.HasStatusQuery == nil || *preview.HasStatusQuery || primary.Load() != 0 {
		t.Fatal(preview, err)
	}
	b, err := f.Execute(ctx, f.site.ID, "", false)
	if err != nil || b.Total != 2 || b.Completed != 2 || b.NewlySigned != 1 || b.NewQuota != 0 || primary.Load() != 2 || fallback.Load() != 1 {
		t.Fatal(b, err)
	}
	r := runOne(t, f.Runner, first)
	if r.State != "signed" || !r.ReceiptOnly || r.RewardValue == nil || *r.RewardValue != "0" || r.RewardSource != "receipt" || r.NewlySigned {
		t.Fatal(r)
	}
	h, err := f.History(ctx, f.site.ID, first.ID, today, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	steps := h[0].Attempts
	if len(steps) != 4 || steps[0].Endpoint != anyrouter.ProtectionPath || steps[0].Code != "protection_ready" {
		t.Fatal(steps)
	}
	steps = steps[1:]
	if len(steps) != 3 || steps[0].Endpoint != anyrouter.ProfilePath || steps[1].Endpoint != anyrouter.SignInPath || steps[1].HTTP == nil || *steps[1].HTTP != 405 || steps[1].Code != "endpoint_missing" || steps[2].Endpoint != anyrouter.CheckinPath {
		t.Fatal(steps)
	}
	a, err := service.AccountByID(ctx, f.DB, first.ID)
	if err != nil || a.Version != 1 || a.VerifiedUserID != 23 {
		t.Fatal(a, err)
	}
	bal, err := service.CachedBalance(ctx, f.DB, a)
	if err != nil || bal.USD == nil || *bal.USD != "0.750000" || bal.RateSource != "site" {
		t.Fatal(bal, err)
	}
}

func TestAnyRouterSubmissionEvidence(t *testing.T) {
	for _, tc := range []struct {
		name               string
		http               int
		body, allow, state string
		posts              int
	}{
		{"marked success", 200, `{"ret":1}`, "", "signed", 1},
		{"empty success", 200, `{"success":true,"message":"  "}`, "", "confirmed", 1},
		{"empty object", 200, `{}`, "", "unknown", 1},
		{"malformed message", 200, `{"success":true,"message":{}}`, "", "unknown", 1},
		{"conflicting duplicate", 200, `{"success":false,"code":0,"message":"今日已签到"}`, "", "unknown", 1},
		{"conflict", 200, `{"success":false,"code":0}`, "", "unknown", 1},
		{"untyped", 200, `{"code":"0"}`, "", "unknown", 1},
		{"negative", 200, `{"success":false,"msg":"not checked in today"}`, "", "unknown", 1},
		{"duplicate", 200, `{"msg":"今日已签到"}`, "", "already_signed", 1},
		{"ordinary conflict", 409, `{"success":true}`, "", "unknown", 1},
		{"business missing", 404, `{"message":"account not found"}`, "", "unknown", 1},
		{"html 404", 404, "<html>404 page not found</html>", "", "unknown", 1},
		{"method ambiguous", 405, "", "GET, POST", "unknown", 1},
		{"forbidden", 403, `{"message":"forbidden"}`, "", "unknown", 1},
		{"challenge", 403, "<html><script src='/cdn-cgi/challenge-platform/x'></script></html>", "", "unknown", 1},
		{"rate limit", 429, `{"success":true}`, "", "unknown", 1},
		{"service down", 503, `{"message":"already checked in today"}`, "", "unknown", 1},
		{"redirect", 307, "", "", "unknown", 1},
		{"both missing", 404, "404 page not found", "", "needs_action", 2},
		{"structured route", 404, `{"code":"route_not_found"}`, "", "needs_action", 2},
		{"disconnected", 0, "", "", "unknown", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					fmt.Fprint(w, `{"success":true,"data":{"id":7}}`)
					return
				}
				posts.Add(1)
				if tc.http == 0 {
					abortResponse(w)
					return
				}
				if tc.allow != "" {
					w.Header().Set("Allow", tc.allow)
				}
				if tc.http == 307 {
					w.Header().Set("Location", "/redirect-target")
				}
				w.WriteHeader(tc.http)
				io.WriteString(w, tc.body)
			}, nil)
			a := f.cookieAccount(t, "user", "session=private", 7)
			run := runOne(t, f.Runner, a)
			if run.State != tc.state || posts.Load() != int32(tc.posts) {
				t.Fatal(run, posts.Load())
			}
			for range 2 {
				if _, err := f.Verify(t.Context(), run.ID); err != nil {
					t.Fatal(err)
				}
				runOne(t, f.Runner, a)
			}
			if posts.Load() != int32(tc.posts) {
				t.Fatal("submission was replayed")
			}
		})
	}
}

func TestAnyRouterCheckedStatusReceiptAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, receipt, state, reward, source string
		checked                              bool
		posts                                int
	}{
		{"new", `{"code":0,"bonus":0}`, "signed", "0", "receipt", false, 1},
		{"completion only", `{"success":true}`, "confirmed", "2 积分", "status", false, 1},
		{"receipt missing", "", "confirmed", "2 积分", "status", false, 1},
		{"duplicate", `{"success":false,"msg":"已经签到过了","message":"Already checked in today"}`, "already_signed", "2 积分", "status", false, 1},
		{"already", "", "already_signed", "2 积分", "status", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			rules := &anyrouter.Config{StatusPath: "/state?d={date}", RewardField: "bonus", DateField: "day", StatusRewardField: "res.0.earned", StatusRule: &checkinrule.StatusRule{Field: "res.0.checked"}}
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/prefix") {
				case anyrouter.ProfilePath:
					fmt.Fprint(w, `{"success":true,"data":{"id":5}}`)
				case "/state":
					if r.URL.Query().Get("d") != today {
						t.Error("wrong query date")
					}
					fmt.Fprintf(w, `{"success":true,"day":%q,"res":[{"checked":%t,"earned":"2 积分"}]}`, today, tc.checked || posts.Load() > 0)
				case anyrouter.SignInPath:
					posts.Add(1)
					if tc.receipt == "" {
						abortResponse(w)
						return
					}
					io.WriteString(w, tc.receipt)
				default:
					t.Error("unexpected route")
				}
			}, rules)
			a := f.cookieAccount(t, "sample", "session=jar", 5)
			r := runOne(t, f.Runner, a)
			if r.State != tc.state || r.ReceiptOnly || r.RewardValue == nil || *r.RewardValue != tc.reward || r.RewardSource != tc.source || posts.Load() != int32(tc.posts) {
				t.Fatal(r, posts.Load())
			}
		})
	}
}

func TestAnyRouterRestartsAfterPost(t *testing.T) {
	for _, tc := range []struct{ name, credential, path string }{
		{"cookie primary", "session=active", anyrouter.SignInPath},
		{"cookie fallback", "session=active", anyrouter.CheckinPath},
	} {
		for _, query := range []bool{false, true} {
			t.Run(fmt.Sprint(tc.name, "-", query), func(t *testing.T) {
				var posts, gets atomic.Int32
				var credited atomic.Bool
				cfg := &anyrouter.Config{}
				if query {
					cfg.StatusPath = "/old-state"
					cfg.StatusRule = &checkinrule.StatusRule{Field: "checked"}
				}
				f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method == "POST" {
						posts.Add(1)
						io.WriteString(w, `{"ret":1}`)
						return
					}
					gets.Add(1)
					switch strings.TrimPrefix(r.URL.Path, "/prefix") {
					case anyrouter.ProfilePath:
						quota := 0
						if credited.Load() {
							quota = 500000
						}
						fmt.Fprintf(w, `{"success":true,"data":{"id":8,"quota":%d}}`, quota)
					case "/old-state":
						credited.Store(true)
						fmt.Fprint(w, `{"success":true,"checked":true}`)
					case "/api/status":
						fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
					default:
						t.Errorf("used edited path %s", r.URL.Path)
					}
				}, cfg)
				ctx := t.Context()
				a, err := f.CreateAccount(ctx, f.site.ID, "account", "", 8, "", service.AccountTokens{Cookie: tc.credential})
				if err != nil {
					t.Fatal(err)
				}
				items, err := f.manual(ctx, "", a.ID)
				if err != nil {
					t.Fatal(err)
				}
				j, err := f.claim(ctx, items[0].id, "manual")
				if err != nil {
					t.Fatal(err)
				}
				session, failure := f.OpenAnyRouterSession(ctx, f.site, a, outbound.Route{})
				if failure != nil {
					t.Fatal(failure)
				}
				j.anyRouterSession = session
				if _, failure = session.Profile(ctx); failure != nil {
					t.Fatal(failure)
				}
				begin := func(endpoint string, previousHTTP int) {
					t.Helper()
					o, e := f.beginSubmitAt(ctx, &j, previousHTTP, endpoint)
					if e != nil || o.state != "" {
						t.Fatal(o, e)
					}
				}
				if a.AnyRouterAuth == anyrouter.CookieAuth && tc.path == anyrouter.CheckinPath {
					begin(anyrouter.SignInPath, 200)
					begin(tc.path, 404)
				} else {
					begin(tc.path, 200)
				}
				if _, failure = session.Submit(ctx, tc.path, "data.reward"); failure != nil {
					t.Fatal(failure)
				}
				// Drop both live owners with no receipt on disk, as on process loss.
				if err = f.DB.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := store.Open(ctx, f.dir, "", false)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.DB.Close()
				reopened.Now = f.Now
				w := Runner{Config: service.Config{Store: reopened}, Client: f.Client}
				f.clock.Add(100)
				_, err = w.EditSite(ctx, f.site.ID, service.SiteEdit{AnyRouter: &anyrouter.Config{StatusPath: "/edited", StatusRule: &checkinrule.StatusRule{Field: "checked"}}})
				if err != nil {
					t.Fatal(err)
				}
				b, err := w.Execute(ctx, "", "", true)
				want := "unknown"
				if query {
					want = "confirmed"
				}
				if err != nil || len(b.Accounts) != 1 || b.Accounts[0].State != want || posts.Load() != 1 {
					t.Fatal(b, err)
				}
				if !query && gets.Load() != 1 {
					t.Fatal("receipt-only recovery issued a GET")
				}
				balance, err := service.CachedBalance(ctx, reopened.DB, a)
				if err != nil || (query && (balance.USD == nil || *balance.USD != "1.000000")) || (!query && balance.USD != nil) {
					t.Fatal("recovery should read the credited balance only after confirmation", balance, err)
				}
				runOne(t, w, a)
				if posts.Load() != 1 {
					t.Fatal("replayed after restart")
				}
			})
		}
	}
}

func TestAnyRouterDatedRecoveryPreservesReceipt(t *testing.T) {
	for _, dateField := range []string{"day", ""} {
		t.Run("date-field-"+dateField, func(t *testing.T) {
			var reads, posts atomic.Int32
			cfg := &anyrouter.Config{StatusPath: "/daily?on={date}", DateField: dateField, StatusRule: &checkinrule.StatusRule{Field: "checked"}}
			var f *fixture
			f = routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/prefix") {
				case anyrouter.ProfilePath:
					fmt.Fprint(w, `{"success":true,"data":{"id":3}}`)
				case anyrouter.SignInPath:
					posts.Add(1)
					fmt.Fprint(w, `{"success":true,"data":{"reward":"礼券"}}`)
				case "/daily":
					if r.URL.Query().Get("on") != today {
						t.Error("did not query the original day")
					}
					switch reads.Add(1) {
					case 1:
						fmt.Fprintf(w, `{"success":true,"checked":false,"day":%q}`, today)
					case 2:
						var ack bool
						var value, source string
						if e := f.DB.QueryRow("SELECT submit_ack,reward_value,reward_source FROM runs").Scan(&ack, &value, &source); e != nil || !ack || value != "礼券" || source != "receipt" {
							t.Error("receipt not committed before verification")
						}
						w.WriteHeader(503)
					default:
						fmt.Fprintf(w, `{"success":true,"checked":true,"day":%q}`, today)
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}, cfg)
			ctx := t.Context()
			late, _ := time.Parse(time.RFC3339, today+"T23:59:55Z")
			f.clock.Store(late.Unix())
			a := f.cookieAccount(t, "sample", "session=opaque", 3)
			first := runOne(t, f.Runner, a)
			if first.State != "verifying" || first.NextTry == nil || *first.NextTry != late.Unix()+60 || first.RewardValue != nil {
				t.Fatal(first)
			}
			if err := f.DB.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(ctx, f.dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer db.DB.Close()
			db.Now = f.Now
			w := Runner{Config: service.Config{Store: db}}
			if _, err = w.EditSite(ctx, f.site.ID, service.SiteEdit{AnyRouter: &anyrouter.Config{}}); err != nil {
				t.Fatal(err)
			}
			f.clock.Add(61)
			b, err := w.Execute(ctx, "", "", true)
			if err != nil || len(b.Accounts) != 1 || posts.Load() != 1 || reads.Load() != 3 {
				t.Fatal(b, err)
			}
			r := b.Accounts[0]
			if dateField == "" {
				if r.State != "unknown" || r.Reason != "date_mismatch" || r.RewardValue != nil {
					t.Fatal(r)
				}
			} else if r.State != "signed" || r.ReceiptOnly || r.RewardValue == nil || *r.RewardValue != "礼券" || r.RewardSource != "receipt" {
				t.Fatal(r)
			}
		})
	}
}

func TestAnyRouterMidnightAndPostBoundary(t *testing.T) {
	for _, point := range []string{"before fallback", "receipt", "challenge"} {
		t.Run(point, func(t *testing.T) {
			var now *atomic.Int64
			var posts atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					fmt.Fprint(w, `{"success":true,"data":{"id":8}}`)
					return
				}
				posts.Add(1)
				now.Add(2)
				switch point {
				case "before fallback":
					http.NotFound(w, r)
					return
				case "challenge":
					w.Header().Set("Cf-Mitigated", "challenge")
					return
				}
				fmt.Fprint(w, `{"success":true,"data":{"reward":100}}`)
			}, nil)
			now = f.clock
			tm, _ := time.Parse(time.RFC3339, today+"T23:59:59Z")
			now.Store(tm.Unix())
			a := f.cookieAccount(t, "one", "session=active", 8)
			r := runOne(t, f.Runner, a)
			if r.Complete() || r.RewardValue != nil || posts.Load() != 1 {
				t.Fatal(r)
			}
			if point == "challenge" && (r.State != "unknown" || r.Reason != "interaction_required") {
				t.Fatal("midnight hid the submission failure", r)
			}
		})
	}
}

func TestAnyRouterEstimateAfterDurableResult(t *testing.T) {
	for _, tc := range []struct{ name, after, state, want string }{
		{"spending", `"quota":300000,"used_quota":450000`, "signed", "1.100000"},
		{"counter reset", `"quota":300000,"used_quota":1`, "signed", ""},
		{"missing usage", `"quota":300000`, "signed", ""},
		{"nonpositive", `"quota":100000,"used_quota":100000`, "signed", ""},
		{"empty success with unrelated credit", `"quota":300000,"used_quota":450000`, "confirmed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var signed atomic.Bool
			var profileReads atomic.Int32
			var f *fixture
			f = routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/prefix") {
				case anyrouter.SignInPath:
					signed.Store(true)
					if tc.state == "confirmed" {
						fmt.Fprint(w, `{"success":true,"msg":""}`)
					} else {
						fmt.Fprint(w, `{"success":true,"msg":"签到成功"}`)
					}
				case anyrouter.ProfilePath:
					profileReads.Add(1)
					data := `"quota":100000,"used_quota":100000`
					if signed.Load() {
						var state string
						if e := f.DB.QueryRow("SELECT state FROM runs").Scan(&state); e != nil || state != tc.state {
							t.Error("reward probe before commit")
						}
						data = tc.after
					}
					fmt.Fprintf(w, `{"success":true,"data":{"id":9,%s}}`, data)
				case "/api/status":
					if r.Header.Get("Cookie") != "" {
						t.Error("cookie on public status")
					}
					http.NotFound(w, r)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}, nil)
			a := f.cookieAccount(t, "one", "session=private", 9)
			r := runOne(t, f.Runner, a)
			if r.State != tc.state || r.NewlySigned != (tc.state == "signed") || tc.want == "" && r.RewardValue != nil || tc.want != "" && (r.RewardValue == nil || *r.RewardValue != tc.want || r.RewardSource != "balance_estimate_usd") {
				t.Fatal(r)
			}
			if profileReads.Load() != 2 {
				t.Fatal("balance and reward did not share the post-check-in profile", profileReads.Load())
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "private") {
				t.Fatal("secret in result")
			}
		})
	}
}
