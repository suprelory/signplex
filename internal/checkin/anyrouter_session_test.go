package checkin

import (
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
	a := f.cookieAccount(t, "one", "session=original")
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
	s, failure := f.OpenCookieSession(wait, f.site, a, outbound.Route{})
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
	a := f.cookieAccount(t, "sample", "session=opaque")
	if r, e := f.TestAccount(ctx, a.ID); e != nil || r.Status != "remote_user_id_required" || calls.Load() != 1 {
		t.Fatal(r, e)
	}
	if e := f.SetCredentials(ctx, a.ID, service.AccountTokens{Cookie: "session=opaque; user_id=77"}); e != nil {
		t.Fatal(e)
	}
	if r, e := f.TestAccount(ctx, a.ID); e != nil || !r.SessionValid || r.VerifiedUserID != 77 || calls.Load() != 3 {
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
		case anyrouter.PrimaryPath:
			posts.Add(1)
			w.Header().Set("Retry-After", "123")
			w.WriteHeader(429)
		default:
			t.Error("unexpected fallback")
		}
	}, &anyrouter.Config{StatusPath: "/state", StatusRule: &checkinrule.StatusRule{Field: "checked", Signed: json.RawMessage("true")}})
	a := f.cookieAccount(t, "sample", "session=test")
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
	a := f.cookieAccount(t, "one", "session=private")
	if r := runOne(t, f.Runner, a); r.Reason != "config_changed" {
		t.Fatal(r)
	}
	if r := runOne(t, f.Runner, a); r.State != "unknown" || posts.Load() != 1 {
		t.Fatal(r)
	}
}
