package checkin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/anyrouter"
	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
	"signplex/internal/service"
	"signplex/internal/store"
)

func TestAnyRouterCredentialReplacementFencesInFlightRotation(t *testing.T) {
	ctx := t.Context()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var oldReads atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("session")
		if err != nil {
			t.Error("missing cookie")
			return
		}
		switch c.Value {
		case "original":
			if oldReads.Add(1) == 2 {
				close(started)
				<-release
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "stale-rotation", Path: "/"})
			}
		case "replacement":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "latest-rotation", Path: "/"})
		case "latest-rotation":
		default:
			t.Error("stale session won")
		}
		fmt.Fprint(w, `{"success":true,"data":{"id":55,"quota":1}}`)
	}, nil)
	defer unblock()
	a := f.cookieAccount(t, "one", "session=original", 55)
	if r, e := f.TestAccount(ctx, a.ID); e != nil || r.Status != "session_valid" {
		t.Fatal(r, e)
	}
	done := make(chan AccountTest, 1)
	go func() { r, _ := f.TestAccount(ctx, a.ID); done <- r }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("test never acquired session")
	}
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	s, failure := f.OpenAnyRouterSession(wait, f.site, a, outbound.Route{})
	cancel()
	if failure == nil || s != nil || failure.Code != "session_busy" {
		t.Fatal("concurrent operation entered active lease", failure)
	}
	if err := f.SetCredentials(ctx, a.ID, service.AccountTokens{Cookie: "session=replacement"}); err != nil {
		t.Fatal(err)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || r.Status != "session_valid" {
		t.Fatal(r, e)
	}
	unblock()
	if r := <-done; r.Status != "credential_changed" {
		t.Fatal("stale response was accepted", r)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || !r.SessionValid {
		t.Fatal(r, e)
	}
	stored, err := service.AccountByID(ctx, f.DB, a.ID)
	if err != nil || stored.Version != 2 || stored.VerifiedUserID != 55 || stored.NeedsCredentials {
		t.Fatal(stored, err)
	}
	if _, err = f.Vault.Token(a.SiteID, a.ID, stored.Box); err == nil {
		t.Fatal("token purpose could read cookie material")
	}
	if _, err = f.Vault.Token("cookie/"+a.SiteID, "another", stored.Box); err == nil {
		t.Fatal("other account could read cookie material")
	}
	raw, err := f.Vault.Token("cookie/"+a.SiteID, a.ID, stored.Box)
	if err != nil || !strings.Contains(raw, "latest-rotation") || strings.Contains(raw, "stale-rotation") {
		t.Fatal("lost manual replacement")
	}
}

func TestAnyRouterUserIDAndExpiredSession(t *testing.T) {
	var posts, calls atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == "POST" {
			posts.Add(1)
			return
		}
		c, err := r.Cookie("session")
		if err != nil {
			t.Error("missing cookie")
			return
		}
		if c.Value == "expired" {
			http.SetCookie(w, &http.Cookie{Name: "session", Path: "/", MaxAge: -1})
			fmt.Fprint(w, `{"success":false,"message":"session expired"}`)
			return
		}
		if r.Header.Get("New-API-User") == "" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message":"Unauthorized, New-Api-User header not provided"}`)
			return
		}
		id := "77"
		if c.Value == "another" {
			id = "88"
		}
		fmt.Fprintf(w, `{"success":true,"data":{"id":%q}}`, id)
	}, nil)
	ctx := t.Context()
	if _, e := f.CreateAccount(ctx, f.site.ID, "missing ID", "", 0, "", service.AccountTokens{Cookie: "session=opaque"}); e == nil {
		t.Fatal("accepted missing user ID")
	}
	a := f.cookieAccount(t, "sample", "session=opaque", 77)
	// Existing Cookie accounts without an explicitly configured ID are blocked locally.
	if _, e := f.DB.Exec("UPDATE accounts SET remote_user_id=NULL WHERE id=?", a.ID); e != nil {
		t.Fatal(e)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || r.Status != "remote_user_id_required" || calls.Load() != 0 {
		t.Fatal(r, e)
	}
	id := int64(77)
	if e := f.SetCredentials(ctx, a.ID, service.AccountTokens{Cookie: "session=opaque", RemoteUserID: &id}); e != nil {
		t.Fatal(e)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || !r.SessionValid || r.VerifiedUserID != 77 || calls.Load() != 1 {
		t.Fatal(r, e)
	}
	if e := f.SetCredentials(ctx, a.ID, service.AccountTokens{Cookie: "session=another"}); e != nil {
		t.Fatal(e)
	}
	if r := runOne(t, f.Runner, a); r.Reason != "identity_changed" || r.State != "needs_action" {
		t.Fatal(r)
	}
	stored, e := service.AccountByID(ctx, f.DB, a.ID)
	if e != nil || !stored.NeedsCredentials || stored.VerifiedUserID != 77 {
		t.Fatal(stored, e)
	}
	other := int64(88)
	if _, e = f.EditAccount(ctx, a.ID, service.AccountEdit{RemoteUserID: &other}); e == nil {
		t.Fatal("rebound identity")
	}
	if e = f.SetCredentials(ctx, a.ID, service.AccountTokens{Cookie: "session=expired"}); e != nil {
		t.Fatal(e)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || r.Status != "auth_invalid" {
		t.Fatal(r, e)
	}
	stored, e = service.AccountByID(ctx, f.DB, a.ID)
	if e != nil || stored.CookieStatus != "auth_invalid" || !stored.NeedsCredentials || posts.Load() != 0 {
		t.Fatal(stored, e)
	}
	state, e := f.Vault.Token("cookie/"+a.SiteID, a.ID, stored.Box)
	if e != nil || strings.Contains(state, "expired") {
		t.Fatal("deletion was lost on authentication failure")
	}
}

func TestAnyRouterStatusGateAndRetryAfter(t *testing.T) {
	var posts, statusCalls atomic.Int32
	var retry atomic.Bool
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/prefix") {
		case anyrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":77}}`)
		case "/state":
			statusCalls.Add(1)
			if !retry.Load() {
				fmt.Fprint(w, `{"success":true,"checked":"false"}`)
				return
			}
			fmt.Fprintf(w, `{"success":true,"checked":%t}`, posts.Load() > 0)
		case anyrouter.SignInPath:
			posts.Add(1)
			w.Header().Set("Retry-After", "123")
			w.WriteHeader(429)
		default:
			t.Error("unexpected fallback")
		}
	}, &anyrouter.Config{StatusPath: "/state", StatusRule: &checkinrule.StatusRule{Field: "checked", Signed: json.RawMessage("true")}})
	a := f.cookieAccount(t, "sample", "session=test", 77)
	if r := runOne(t, f.Runner, a); r.State != "needs_action" || r.Reason != "status_mapping" || posts.Load() != 0 {
		t.Fatal(r)
	}
	retry.Store(true)
	r := runOne(t, f.Runner, a)
	if r.State != "verifying" || r.Reason != "rate_limit" || r.NextTry == nil || *r.NextTry != f.Now().Unix()+123 || statusCalls.Load() != 2 {
		t.Fatal(r)
	}
	if r = runOne(t, f.Runner, a); r.State != "verifying" || statusCalls.Load() != 2 {
		t.Fatal(r)
	}
	f.clock.Add(123)
	if r = runOne(t, f.Runner, a); r.State != "confirmed" || posts.Load() != 1 || statusCalls.Load() != 3 {
		t.Fatal(r)
	}
}

func TestAnyRouterFallbackRechecksConfig(t *testing.T) {
	var f *fixture
	var posts atomic.Int32
	f = routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"success":true,"data":{"id":9}}`)
			return
		}
		if posts.Add(1) > 1 {
			t.Error("POST after rule change")
		}
		if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{AnyRouter: &anyrouter.Config{RewardField: "other"}}); err != nil {
			t.Error(err)
		}
		http.NotFound(w, r)
	}, nil)
	a := f.cookieAccount(t, "one", "session=private", 9)
	if r := runOne(t, f.Runner, a); r.Reason != "config_changed" {
		t.Fatal(r)
	}
	if r := runOne(t, f.Runner, a); r.State != "unknown" || posts.Load() != 1 {
		t.Fatal(r)
	}
}

func TestAnyRouterChallengeDiagnostics(t *testing.T) {
	const statePath = "/daily"
	for _, tc := range []struct {
		name, credential, endpoint, step, kind, body string
		httpStatus                                   int
	}{
		{"profile header", "session=sample", anyrouter.ProfilePath, "status", "cloudflare", "", 200},
		{"profile HTML", "session=sample", anyrouter.ProfilePath, "status", "acw_sc__v2", "<html>acw_sc__v2</html>", 200},
		{"status HTML", "session=sample", statePath, "status", "turnstile", "<html>Turnstile</html>", 403},
		{"status error", "session=sample", statePath, "status", "turnstile", `{"success":false,"message_key":"Turnstile token is empty"}`, 200},
		{"submission HTML", "session=sample", anyrouter.SignInPath, "submit", "captcha", "<html>CAPTCHA</html>", 200},
		{"verification HTML", "session=sample", statePath, "verify", "cloudflare", "<html>cf-chl-test</html>", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/prefix")
				if r.Method == http.MethodPost {
					posts.Add(1)
				}
				if path == tc.endpoint && (tc.step != "verify" || posts.Load() > 0) {
					if tc.body == "" {
						w.Header().Set("Cf-Mitigated", "challenge")
					}
					w.WriteHeader(tc.httpStatus)
					fmt.Fprint(w, tc.body)
					return
				}
				switch path {
				case anyrouter.ProfilePath:
					fmt.Fprint(w, `{"success":true,"data":{"id":31}}`)
				case statePath:
					fmt.Fprint(w, `{"success":true,"checked":false}`)
				case anyrouter.SignInPath:
					fmt.Fprint(w, `{"success":true}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, path)
				}
			}, &anyrouter.Config{StatusPath: statePath + "?day={date}", StatusRule: &checkinrule.StatusRule{Field: "checked"}})
			ctx := t.Context()
			a, err := f.CreateAccount(ctx, f.site.ID, "account", "", 31, "", service.AccountTokens{Cookie: tc.credential})
			if err != nil {
				t.Fatal(err)
			}
			preview, err := f.TestAccount(ctx, a.ID)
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
			history, err := f.History(ctx, "", "", "", run.ID)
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
				t.Fatal("a challenge triggered another submission")
			}
		})
	}
}

func TestAnyRouterV12CookieStillWorksAfterMigration(t *testing.T) {
	var posts atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=original" || r.Header.Get("Authorization") != "" {
			t.Error("stored credential was not sent as its original Cookie")
		}
		switch strings.TrimPrefix(r.URL.Path, "/prefix") {
		case anyrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":27}}`)
		case anyrouter.SignInPath:
			if posts.Add(1) == 1 {
				fmt.Fprint(w, `{"success":true,"message":"签到成功"}`)
			} else {
				fmt.Fprint(w, `{"success":true}`)
			}
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
		}
	}, nil)
	ctx := t.Context()
	a := f.cookieAccount(t, "original account", "session=original", 27)
	run := runOne(t, f.Runner, a)
	stored, err := service.AccountByID(ctx, f.DB, a.ID)
	if err != nil || run.State != "signed" || stored.VerifiedUserID != 27 {
		t.Fatal(run, err)
	}
	// Recreate the v12 schema with a real encrypted account and finished attempts.
	if _, err = f.DB.ExecContext(ctx, `DROP TRIGGER notification_run_result;
DROP TABLE history_cleanup_items; DROP TABLE history_cleanup_jobs; DROP TABLE history_cleanup_settings; DROP INDEX runs_cleanup_date;
DROP TRIGGER remember_run_id; ALTER TABLE settings DROP COLUMN last_run_id;
DROP TABLE notification_delivery_attempts; DROP TABLE notification_deliveries; DROP TABLE notification_run_changes;
DROP TABLE notification_batch_targets; DROP TABLE notification_batch_members; DROP TABLE notification_batches;
DROP TABLE notification_channels; DROP TABLE notification_rate_limits;
DROP TRIGGER balance_proxy_changed; DROP TRIGGER balance_site_proxy_changed; DROP TRIGGER balance_account_changed;
DROP TABLE custom_http_checkin_configs; ALTER TABLE accounts DROP COLUMN custom_credential_fields; ALTER TABLE attempts DROP COLUMN method;
DROP TABLE account_balances; ALTER TABLE accounts DROP COLUMN balance_revision;
DROP TABLE verification_tasks; DROP TABLE verification_platforms; ALTER TABLE attempts DROP COLUMN response_detail; ALTER TABLE runs DROP COLUMN receipt_quota;
ALTER TABLE anyrouter_sessions DROP COLUMN auth_mode;
ALTER TABLE attempts DROP COLUMN challenge;
PRAGMA user_version=12;`); err != nil {
		t.Fatal(err)
	}
	if err = f.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	db.Now = f.Now
	w := Runner{Config: service.Config{Store: db}}
	upgraded, err := service.AccountByID(ctx, w.DB, a.ID)
	if err != nil || upgraded.AnyRouterAuth != anyrouter.CookieAuth || upgraded.VerifiedUserID != stored.VerifiedUserID || upgraded.Version != stored.Version || !bytes.Equal(upgraded.Box, stored.Box) {
		t.Fatal("migration changed the credential or its identity", err)
	}
	history, err := w.History(ctx, f.site.ID, a.ID, run.Day, run.ID)
	if err != nil || len(history) != 1 || history[0].State != "signed" || len(history[0].Attempts) != 3 {
		t.Fatal(history, err)
	}
	for _, attempt := range history[0].Attempts {
		if attempt.Challenge != "" {
			t.Fatal("a pre-upgrade attempt gained a challenge")
		}
	}
	if checked, err := w.TestAccount(ctx, a.ID); err != nil || !checked.SessionValid || checked.VerifiedUserID != 27 {
		t.Fatal(checked, err)
	}
	if r := runOne(t, w, upgraded); r.ID != run.ID || posts.Load() != 1 {
		t.Fatal("replayed the pre-upgrade task", r)
	}
	f.clock.Add(86400)
	if r := runOne(t, w, upgraded); r.State != "confirmed" || r.NewlySigned || posts.Load() != 2 {
		t.Fatal("could not sign in the next day", r)
	}
}
