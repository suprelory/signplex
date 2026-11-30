package checkin

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/outbound"
	"signplex/internal/service"
)

func TestAnyRouterReplacementFencesInFlightRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var oldReads atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/user/checkin" && r.Method == "GET" {
			status(w, false)
			return
		}
		if r.URL.Path != "/prefix/api/user/self" || r.Method != "GET" {
			t.Error("unexpected endpoint")
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer test-access-token":
			if oldReads.Add(1) == 2 {
				close(started)
				<-release
			}
		case "Bearer replacement-token":
		default:
			t.Error("unexpected access token")
		}
		fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
	})
	defer unblock()
	ctx := t.Context()
	a := f.tokenAccount(t)
	if r, err := f.TestAccount(ctx, a.ID); err != nil || r.Status != "ready" {
		t.Fatal(r, err)
	}
	done := make(chan AccountTest, 1)
	go func() { r, _ := f.TestAccount(ctx, a.ID); done <- r }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request never acquired lease")
	}
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	session, failure := f.OpenAnyRouterSession(wait, f.site, a, outbound.Route{})
	cancel()
	if failure == nil || session != nil || failure.Code != "session_busy" {
		t.Fatal("concurrent operation entered active lease", failure)
	}
	if err := f.SetCredentials(ctx, a.ID, service.AccountTokens{AccessToken: new("replacement-token")}); err != nil {
		t.Fatal(err)
	}
	if r, err := f.TestAccount(ctx, a.ID); err != nil || r.Status != "ready" {
		t.Fatal(r, err)
	}
	unblock()
	if r := <-done; r.Status != "credential_changed" {
		t.Fatal("accepted stale response", r)
	}
	stored, err := service.AccountByID(ctx, f.DB, a.ID)
	if err != nil || stored.Version != 2 || stored.VerifiedUserID != 71 || stored.NeedsCredentials {
		t.Fatal(stored, err)
	}
	scope := "anyrouter/access-token/" + a.SiteID
	if _, err = f.Vault.Token(a.SiteID, a.ID, stored.Box); err == nil {
		t.Fatal("wrong purpose decrypted token")
	}
	if _, err = f.Vault.Token(scope, "another", stored.Box); err == nil {
		t.Fatal("wrong account decrypted token")
	}
	if raw, err := f.Vault.Token(scope, a.ID, stored.Box); err != nil || raw != "replacement-token" {
		t.Fatal("lost manual replacement", err)
	}
}

func TestAnyRouterIdentityBindingAndInvalidToken(t *testing.T) {
	var posts atomic.Int32
	f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			t.Error("unexpected submission")
			return
		}
		if r.URL.Path == "/prefix/api/user/checkin" {
			status(w, false)
			return
		}
		if r.URL.Path != "/prefix/api/user/self" {
			t.Error("unexpected endpoint")
			return
		}
		if r.Header.Get("Authorization") == "Bearer expired-token" {
			fmt.Fprint(w, `{"success":false,"message_key":"auth.access_token_invalid"}`)
			return
		}
		id := 71
		if r.Header.Get("Authorization") == "Bearer other-account" {
			id = 88
		}
		fmt.Fprintf(w, `{"success":true,"data":{"id":%d}}`, id)
	})
	ctx := t.Context()
	if _, err := f.CreateAccount(ctx, f.site.ID, "missing ID", "", 0, "", service.AccountTokens{AccessToken: new("token")}); err == nil {
		t.Fatal("accepted missing ID")
	}
	a := f.tokenAccount(t)
	if r, err := f.TestAccount(ctx, a.ID); err != nil || !r.SessionValid || r.VerifiedUserID != 71 {
		t.Fatal(r, err)
	}
	if err := f.SetCredentials(ctx, a.ID, service.AccountTokens{AccessToken: new("other-account")}); err != nil {
		t.Fatal(err)
	}
	if r := runOne(t, f.Runner, a); r.Reason != "identity_changed" || r.State != "needs_action" {
		t.Fatal(r)
	}
	stored, err := service.AccountByID(ctx, f.DB, a.ID)
	if err != nil || !stored.NeedsCredentials || stored.VerifiedUserID != 71 {
		t.Fatal(stored, err)
	}
	if _, err = f.EditAccount(ctx, a.ID, service.AccountEdit{RemoteUserID: new(int64(88))}); err == nil {
		t.Fatal("rebound verified identity")
	}
	if err = f.SetCredentials(ctx, a.ID, service.AccountTokens{AccessToken: new("expired-token")}); err != nil {
		t.Fatal(err)
	}
	if r, err := f.TestAccount(ctx, a.ID); err != nil || r.Status != "auth_invalid" {
		t.Fatal(r, err)
	}
	stored, err = service.AccountByID(ctx, f.DB, a.ID)
	if err != nil || stored.SessionStatus != "auth_invalid" || !stored.NeedsCredentials || posts.Load() != 0 {
		t.Fatal(stored, err)
	}
}
