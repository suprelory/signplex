package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/outbound"
	"signplex/internal/store"
	"signplex/internal/storetest"
	"signplex/internal/sub2api"
)

type panelFixture struct {
	Config
	site  Site
	clock *atomic.Int64
	dir   string
}

func sessionFixture(t *testing.T, h http.HandlerFunc) panelFixture {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := storetest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := new(atomic.Int64)
	clock.Store(time.Date(2026, 11, 28, 8, 20, 0, 0, time.UTC).UnixMilli())
	db.Now = func() time.Time { return time.UnixMilli(clock.Load()) }
	cfg := Config{Store: db}
	site, err := cfg.CreateSite(t.Context(), Site{Kind: sub2api.Kind, Name: "fork", BaseURL: srv.URL + "/panel", Timezone: "UTC", Cron: "20 8 * * *", Sub2API: &sub2api.Config{StatusPath: "/status", SubmitPath: "/check"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	return panelFixture{cfg, site, clock, dir}
}
func (f panelFixture) account(t *testing.T, name string, tokens AccountTokens) Account {
	t.Helper()
	a, err := f.CreateAccount(t.Context(), f.site.ID, name, "", 0, "", tokens)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func rotated(w http.ResponseWriter, suffix string) {
	fmt.Fprintf(w, `{"code":0,"data":{"access_token":"access-%s","refresh_token":"refresh-%s","token_type":"Bearer","expires_in":60}}`, suffix, suffix)
}

func TestConcurrentExpiredReadsShareRotationAndAdoptLate401(t *testing.T) {
	var refreshed, oldGets atomic.Int32
	bothOld := make(chan struct{})
	newAccessSeen := make(chan struct{})
	var once sync.Once
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Fixture-UA" {
			t.Error("incorrect UA")
		}
		switch r.URL.Path {
		case "/panel/api/v1/auth/refresh":
			var payload map[string]string
			if r.Method != "POST" || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 1 || payload["refresh_token"] != "refresh-old" {
				t.Error("unexpected refresh protocol")
			}
			refreshed.Add(1)
			rotated(w, "next")
		case "/panel/api/v1/auth/me":
			switch r.Header.Get("Authorization") {
			case "Bearer access-old":
				if oldGets.Add(1) == 1 {
					select {
					case <-bothOld:
					case <-r.Context().Done():
						return
					}
				} else {
					close(bothOld)
					select {
					case <-newAccessSeen:
					case <-r.Context().Done():
						return
					}
				}
				w.WriteHeader(401)
				io.WriteString(w, `{"code":"TOKEN_EXPIRED"}`)
			case "Bearer access-next":
				once.Do(func() { close(newAccessSeen) })
				io.WriteString(w, `{"code":0,"data":{"id":4,"balance":12.00000000000000000001}}`)
			default:
				t.Error("wrong access token")
			}
		default:
			t.Error("wrong path")
			w.WriteHeader(404)
		}
	})
	if _, err := f.SetUserAgent(t.Context(), "Fixture-UA"); err != nil {
		t.Fatal(err)
	}
	a := f.account(t, "one", AccountTokens{AuthToken: "access-old", Refresh: "refresh-old"})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			got, failure := f.Panel(f.site, a, outbound.Route{}).Balance(t.Context())
			if failure != nil || got != "12.00000000000000000001" {
				t.Error(got, failure)
			}
		})
	}
	wg.Wait()
	a, err := AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || refreshed.Load() != 1 || a.Version != 1 || a.LastRunAt != nil || a.RefreshResult != "refreshed" || a.ExpiresAt == nil || *a.ExpiresAt != f.clock.Load()+60000 {
		t.Fatal("unexpected rotated session", err)
	}
	var box []byte
	var due int64
	if err = f.DB.QueryRow("SELECT refresh_box,refresh_due_ms FROM sub2api_sessions WHERE account_id=?", a.ID).Scan(&box, &due); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(box, []byte("refresh-next")) || bytes.Contains(a.Box, []byte("access-next")) || due != f.clock.Load()+48000 {
		t.Fatal("storage/refresh due invalid")
	}
	if token, e := f.Vault.Token("refresh/"+f.site.ID, a.ID, box); e != nil || token != "refresh-next" {
		t.Fatal("invalid refresh box")
	}
	if _, e := f.Vault.Token(f.site.ID, a.ID, box); e == nil {
		t.Fatal("refresh/access boxes interchangeable")
	}
}

func TestRefreshDoesNotOverwriteManualReplacement(t *testing.T) {
	entered := make(chan struct{})
	released := make(chan struct{})
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panel/api/v1/auth/refresh" {
			close(entered)
			<-released
			rotated(w, "late")
			return
		}
		t.Error("old operation continued after manual replacement")
	})
	expired := f.clock.Load() - 1
	a := f.account(t, "one", AccountTokens{AuthToken: "first", Refresh: "refresh-first", ExpiresAt: &expired})
	done := make(chan *outbound.Failure, 1)
	go func() { _, failure := f.Panel(f.site, a, outbound.Route{}).Balance(t.Context()); done <- failure }()
	<-entered
	err := f.SetCredentials(t.Context(), a.ID, AccountTokens{AuthToken: "manual"})
	close(released)
	if err != nil {
		t.Fatal(err)
	}
	if failed := <-done; failed == nil || failed.Code != "credential_changed" {
		t.Fatal(failed)
	}
	a, err = AccountByID(t.Context(), f.DB, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.Credential(a)
	if err != nil || c.Token != "manual" || a.Version != 2 || a.HasRefresh || a.ExpiresAt != nil {
		t.Fatal("manual credentials overwritten")
	}
}

func TestBackgroundRefreshBackoffAndTerminalResult(t *testing.T) {
	var calls atomic.Int32
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/panel/api/v1/auth/refresh" {
			t.Error("scanner executed check-in")
		}
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "180")
			w.WriteHeader(429)
		default:
			w.WriteHeader(401)
			io.WriteString(w, `{"code":401,"reason":"REFRESH_TOKEN_REUSED"}`)
		}
	})
	expires := f.clock.Load() + 30000
	a := f.account(t, "one", AccountTokens{AuthToken: "one", Refresh: "first", ExpiresAt: &expires})
	b := f.account(t, "two", AccountTokens{AuthToken: "two", Refresh: "second", ExpiresAt: &expires})
	off := false
	if _, err := f.EditAccount(t.Context(), b.ID, AccountEdit{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		if err := f.RefreshDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	scan()
	if calls.Load() != 1 {
		t.Fatal("cooldown not observed")
	}
	// Another account imported after the rate limit shares the same site's cooldown.
	on := true
	if _, err := f.EditAccount(t.Context(), b.ID, AccountEdit{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	scan()
	if calls.Load() != 1 {
		t.Fatal("site cooldown not shared")
	}
	f.clock.Add(180000)
	scan()
	scan()
	if calls.Load() != 3 {
		t.Fatal("terminal refresh retried", calls.Load())
	}
	for _, id := range []string{a.ID, b.ID} {
		got, err := AccountByID(t.Context(), f.DB, id)
		if err != nil || got.LastRunAt != nil || got.RefreshResult != "refresh_invalid" {
			t.Fatal(got.RefreshResult, err)
		}
	}
}

func TestPanelAddressChangeRechecksKnownIdentity(t *testing.T) {
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/panel/api/v1/auth/me":
			fmt.Fprint(w, `{"code":0,"data":{"id":7,"balance":0}}`)
		case "/panel/moved/api/v1/auth/me":
			fmt.Fprint(w, `{"code":0,"data":{"id":8,"balance":0}}`)
		default:
			t.Error("queried status before confirming identity at the new address")
		}
	})
	a := f.account(t, "one", AccountTokens{AuthToken: "one", Refresh: "one-refresh"})
	old := f.Panel(f.site, a, outbound.Route{})
	if _, failure := old.Balance(t.Context()); failure != nil {
		t.Fatal(failure)
	}
	// A profile read begun before the move must not clear the new identity check.
	pending, failure := old.state(t.Context())
	if failure != nil {
		t.Fatal(failure)
	}
	profile, failure := old.client.Request(t.Context(), "GET", profilePath, "one", nil)
	if failure != nil {
		t.Fatal(failure)
	}
	moved, err := f.EditSite(t.Context(), f.site.ID, SiteEdit{URL: new(f.site.BaseURL + "/moved"), AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := old.Balance(t.Context()); failure == nil || failure.Code != "config_changed" {
		t.Fatal("old client could still access the session", failure)
	}
	if failure := old.identify(t.Context(), pending, profile); failure == nil {
		t.Fatal("accepted a profile read from the old address")
	}
	_, failure = f.Panel(moved, a, outbound.Route{}).Status(t.Context(), *moved.Sub2API, "2026-11-28", time.UTC)
	if failure == nil || failure.Code != "identity_changed" {
		t.Fatal("missed identity change", failure)
	}
}

func TestKnownIdentityRevalidatedBeforeCheckin(t *testing.T) {
	var profileID atomic.Int64
	profileID.Store(7)
	var statusGets atomic.Int32
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/panel/api/v1/auth/me":
			fmt.Fprintf(w, `{"code":0,"data":{"id":%d,"balance":0}}`, profileID.Load())
		case "/panel/api/v1/auth/refresh":
			profileID.Store(21)
			rotated(w, "different")
		default:
			statusGets.Add(1)
		}
	})
	expires := f.clock.Load() + 300000
	a := f.account(t, "one", AccountTokens{AuthToken: "one", Refresh: "one-refresh", ExpiresAt: &expires})
	if _, failure := f.Panel(f.site, a, outbound.Route{}).Balance(t.Context()); failure != nil {
		t.Fatal(failure)
	}
	f.clock.Add(200000)
	_, failed := f.Panel(f.site, a, outbound.Route{}).Status(t.Context(), *f.site.Sub2API, "2026-11-28", time.UTC)
	if failed == nil || failed.Code != "identity_changed" || statusGets.Load() != 0 {
		t.Fatal(failed)
	}
	got, err := AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || got.RefreshResult != "identity_changed" {
		t.Fatal(err, got.RefreshResult)
	}
}

func TestRefreshFinishesAfterReadCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) { close(started); <-release; rotated(w, "saved") })
	expires := f.clock.Load()
	a := f.account(t, "one", AccountTokens{AuthToken: "one", Refresh: "refresh", ExpiresAt: &expires})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _, _ = f.Panel(f.site, a, outbound.Route{}).Balance(ctx) }()
	<-started
	cancel()
	close(release)
	<-done
	got, err := AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || got.RefreshResult != "refreshed" || got.Version != 1 {
		t.Fatal("lost refresh after cancellation", err)
	}
}

func TestDueExchangeIsSharedBetweenStoreConnections(t *testing.T) {
	var exchanges atomic.Int32
	entered := make(chan struct{})
	proceed := make(chan struct{})
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panel/api/v1/auth/refresh" {
			if exchanges.Add(1) == 1 {
				close(entered)
			}
			<-proceed
			rotated(w, "shared")
			return
		}
		if r.Header.Get("Authorization") != "Bearer access-shared" {
			t.Error("reader used superseded credential")
		}
		io.WriteString(w, `{"code":0,"data":{"id":8,"balance":0}}`)
	})
	peer, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.Now = f.Now
	expires := f.clock.Load()
	a := f.account(t, "one", AccountTokens{AuthToken: "old", Refresh: "shared-old", ExpiresAt: &expires})
	result := make(chan error, 3)
	go func() { result <- f.RefreshDue(t.Context()) }()
	<-entered
	for range 2 {
		go func() {
			_, failure := (Config{Store: peer}).Panel(f.site, a, outbound.Route{}).Balance(t.Context())
			if failure != nil {
				result <- failure
			} else {
				result <- nil
			}
		}()
	}
	close(proceed)
	for range 3 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if exchanges.Load() != 1 {
		t.Fatal("multiple rotating exchanges", exchanges.Load())
	}
}

func TestLostRefreshResponseBacksOffWithOriginalCredentials(t *testing.T) {
	var requests atomic.Int32
	f := sessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/panel/api/v1/auth/refresh" {
			t.Error("read with expired token")
			return
		}
		if requests.Add(1) == 1 {
			io.WriteString(w, `{"code":0,"data":{"access_token":"incomplete"}}`)
			return
		}
		w.WriteHeader(401)
		io.WriteString(w, `{"reason":"REFRESH_TOKEN_INVALID"}`)
	})
	expires := f.clock.Load() - 1
	a := f.account(t, "one", AccountTokens{AuthToken: "old", Refresh: "refresh-old", ExpiresAt: &expires})
	for range 2 {
		if err := f.RefreshDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := AccountByID(t.Context(), f.DB, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := f.Credential(got)
	if err != nil || cred.Token != "old" || !got.HasRefresh || got.RefreshResult != "invalid_response" || requests.Load() != 1 {
		t.Fatal("partial refresh overwrote session or retried too early")
	}
	f.clock.Add(60000)
	if err := f.RefreshDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err = AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || !got.NeedsCredentials || got.RefreshResult != "refresh_invalid" || requests.Load() != 2 {
		t.Fatal("consumed refresh did not request manual replacement")
	}
}
