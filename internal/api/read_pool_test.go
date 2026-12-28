package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"signplex/internal/service"
)

func TestIndependentReadsDuringWrite(t *testing.T) {
	runner := testRunner(t)
	ctx := t.Context()
	site, err := runner.AddSite(ctx, "fixture", "https://site.invalid", "UTC", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	account, err := runner.CreateAccount(ctx, site.ID, "fixture", "", 0, "", service.AccountTokens{Token: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := runner.SaveProxy(ctx, "", service.ProxyInput{Name: "fixture", URL: new("http://proxy.invalid:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runner.DB.ExecContext(ctx, `INSERT INTO site_icons(site_id,base_url,content_type,image,refresh_at)
		VALUES (?,?,'image/png',X'0102',?)`, site.ID, site.BaseURL, runner.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err = runner.SetUserAgent(ctx, "before"); err != nil {
		t.Fatal(err)
	}

	handler := New(runner, "")
	get := func(path, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/v1/"+path, nil)
		req.RemoteAddr = "127.0.0.1:3000"
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if ctx.Err() != nil || res.Code != http.StatusOK || !strings.Contains(res.Body.String(), want) {
			t.Fatalf("GET %s: %d %q, want %q (context: %v)", path, res.Code, res.Body.String(), want, ctx.Err())
		}
	}

	tx, err := runner.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE settings SET user_agent='after' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	before := runner.DB.Stats().WaitCount
	get("settings", "before")
	get("proxies", proxy.ID)
	get("sites", site.ID)
	get("sites/"+site.ID+"/accounts", account.ID)
	get("sites/"+site.ID+"/accounts/"+account.ID+"/balance", "credential_version")
	get("sites/"+site.ID+"/icon", "\x01\x02")
	get("notification-channels", "[]")
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	route, err := runner.ProxyRoute(readCtx, proxy.ID)
	if err != nil {
		t.Fatal(err)
	}
	route.Close()
	if delta := runner.DB.Stats().WaitCount - before; delta != 0 {
		t.Fatalf("reads waited on writer %d times", delta)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	get("settings", "after")
	if _, err = runner.SetUserAgent(ctx, "updated"); err != nil {
		t.Fatal(err)
	}
	get("settings", "updated")
}
