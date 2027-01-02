package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
	"signplex/internal/storetest"
	"signplex/internal/verification/verificationtest"
)

func testRunner(t *testing.T) checkin.Runner {
	t.Helper()
	db, err := storetest.Open(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return checkin.Runner{Config: service.Config{Store: db}}
}

func TestManagementErrorIdentifiesRequestWithoutLoggingInputs(t *testing.T) {
	runner := testRunner(t)
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	handler := New(runner, "")
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/sites/private-fixture-path/accounts?token=private-fixture-query", nil)
	request.RemoteAddr = "127.0.0.1:4321"
	request.Header.Set("X-Request-ID", "private-fixture-untrusted-id")
	request.AddCookie(&http.Cookie{Name: "session", Value: "private-fixture-cookie"})
	reply := httptest.NewRecorder()
	handler.ServeHTTP(reply, request)
	id := reply.Header().Get("X-Request-ID")
	if reply.Code != 500 || id == "" || !strings.Contains(reply.Body.String(), id) || strings.Contains(logs.String(), "private-fixture") {
		t.Fatal("missing correlation ID or unsanitized management error")
	}
	var entry map[string]any
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["request_id"] != id || entry["method"] != "GET" || entry["route"] != "/api/v1/sites/{site}/accounts" ||
		entry["http_status"] != 500.0 || entry["level"] != "ERROR" {
		t.Fatal(entry)
	}
}

func TestWorkspaceHistoryRoutes(t *testing.T) {
	h := New(testRunner(t), "test-admin")
	const base = "https://panel.example"
	root := compressionRequest(h, "GET", base+"/", "", nil)
	if root.Code != http.StatusOK || !strings.Contains(root.Body.String(), `id="root"`) {
		t.Fatal("missing workspace entry")
	}
	for _, path := range []string{
		"/sites", "/sites/site-id", "/accounts?status=done", "/schedule", "/runs?state=failed&page=2",
		"/settings", "/settings/network", "/settings/cleanup", "/settings/verification", "/settings/notifications/",
	} {
		t.Run(path, func(t *testing.T) {
			resp := compressionRequest(h, "GET", base+path, "", nil)
			if resp.Code != http.StatusOK || resp.Body.String() != root.Body.String() || resp.Header().Get("Location") != "" {
				t.Fatalf("expected the workspace entry, got HTTP %d", resp.Code)
			}
			for _, name := range []string{"Content-Type", "Cache-Control", "Content-Security-Policy"} {
				if got := resp.Header().Get(name); got == "" || got != root.Header().Get(name) {
					t.Errorf("unexpected %s: %q", name, got)
				}
			}
			compressed := compressionRequest(h, "GET", base+path, "gzip", nil)
			if decodedBody(t, compressed) != root.Body.String() {
				t.Error("incorrect compressed workspace entry")
			}
			head := compressionRequest(h, "HEAD", base+path, "", nil)
			if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != root.Header().Get("Content-Type") {
				t.Errorf("unexpected HEAD response: %d %v", head.Code, head.Header())
			}
		})
	}
	for _, path := range []string{"/assets/missing.js", "/missing.css", "/missing", "/sites/missing.js", "/sites/id/extra", "/settings/unknown", "/api/v1/missing"} {
		resp := compressionRequest(h, "GET", base+path, "", http.Header{"Accept": {"text/html"}})
		if resp.Code != http.StatusNotFound || strings.Contains(resp.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: expected a 404, got %d %v", path, resp.Code, resp.Header())
		}
	}
}

func TestEmbeddedWorkspaceAndAdminSession(t *testing.T) {
	runner := testRunner(t)
	verificationtest.Install(t, runner.DB)
	h := New(runner, "test-admin")
	request := func(method, path, body, origin string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://panel.example"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, rec.Code, want)
		}
		return rec
	}
	root := request("GET", "/", "", "", nil, 200)
	path := regexp.MustCompile(`src="(/assets/[^"]+\.js)"`).FindStringSubmatch(root.Body.String())
	if len(path) != 2 {
		t.Fatal("embedded HTML does not reference a JS bundle")
	}
	asset := request("GET", path[1], "", "", nil, 200)
	if asset.Body.Len() < 1000 || !strings.Contains(asset.Header().Get("Content-Type"), "javascript") {
		t.Fatal("missing bundled app")
	}
	compressed := compressionRequest(h, "GET", "https://panel.example"+path[1], "gzip", nil)
	if !strings.Contains(compressed.Header().Get("Cache-Control"), "immutable") || decodedBody(t, compressed) != asset.Body.String() {
		t.Fatal("incorrect gzip variant of the embedded bundle")
	}

	const session = "/api/v1/session"
	const overview = "/api/v1/overview"
	const globalSettings = "/api/v1/settings"
	sessionGzip := compressionRequest(h, "GET", "https://panel.example"+session, "gzip", nil)
	if sessionGzip.Header().Get("Cache-Control") != "no-store" || !json.Valid([]byte(decodedBody(t, sessionGzip))) {
		t.Fatal("incorrect compressed session response")
	}
	request("GET", overview, "", "", nil, 401)
	request("POST", "/api/v1/schedule/preview", "{}", "", nil, 401)
	request("GET", globalSettings, "", "", nil, 401)
	request("PUT", globalSettings, `{"user_agent":"custom"}`, "", nil, 401)
	const platforms = "/api/v1/verification-platforms"
	const pigeon = platforms + "/pigeonw"
	request("GET", platforms, "", "", nil, 401)
	request("PATCH", pigeon, `{"enabled":true}`, "", nil, 401)
	request("DELETE", pigeon+"/credential", "", "", nil, 401)
	request("POST", pigeon+"/balance/refresh", "", "", nil, 401)
	request("POST", session, `{"token":"test-admin"}`, "https://different.example", nil, 403)
	request("POST", session, `{"token":"incorrect"}`, "https://panel.example", nil, 401)
	login := request("POST", session, `{"token":"test-admin"}`, "https://panel.example", nil, 200)
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Value == "test-admin" {
		t.Fatal("incorrect session cookie")
	}
	private := request("GET", overview, "", "", cookies[0], 200)
	if private.Header().Get("Cache-Control") != "no-store" || strings.Contains(private.Body.String(), "test-admin") {
		t.Fatal("management response exposed credentials or allowed caching")
	}
	checkSettings := func(method, body, want string) {
		t.Helper()
		resp := request(method, globalSettings, body, "https://panel.example", cookies[0], 200)
		var got settings
		if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || got.UserAgent != want {
			t.Fatalf("unexpected settings response %q", resp.Body.String())
		}
	}
	checkSettings("GET", "", service.DefaultUserAgent)
	checkSettings("PUT", `{"user_agent":" Custom/1.0 "}`, "Custom/1.0")
	for _, invalid := range []string{`{}`, `{"user_agent":null}`, `{"user_agent":"foo\r\nbar"}`, `{"user_agent":"a\u0000b"}`} {
		request("PUT", globalSettings, invalid, "", cookies[0], 400)
	}
	checkSettings("GET", "", "Custom/1.0")
	checkSettings("PUT", `{"user_agent":""}`, service.DefaultUserAgent)
	request("PATCH", pigeon, `{"enabled":true}`, "https://different.example", cookies[0], 403)
	request("PATCH", pigeon, `{"enabled":true}`, "", cookies[0], 400)
	request("PATCH", pigeon, `{"enabled":true,"api_key":"a\rb"}`, "", cookies[0], 400)
	request("POST", pigeon+"/balance/refresh", "", "", cookies[0], 409)
	request("PATCH", platforms+"/unknown", `{"enabled":true}`, "", cookies[0], 404)
	request("POST", platforms+"/unknown/balance/refresh", "", "", cookies[0], 404)
	const solver = platforms + "/cloudflare-solver"
	request("POST", solver+"/test", "", "https://different.example", cookies[0], 403)
	request("POST", solver+"/test", "", "", cookies[0], 409)
	request("POST", pigeon+"/test", "", "", cookies[0], 409)
	request("POST", solver+"/balance/refresh", "", "", cookies[0], 404)
	request("PATCH", pigeon, `{"base_url":"https://cloudflare.pigeonw.com"}`, "", cookies[0], 200)
	request("PATCH", solver, `{"enabled":true,"base_url":"http://solver.internal:3000"}`, "", cookies[0], 400)
	request("PATCH", solver, `{"base_url":"http://user:pass@solver.internal:3000"}`, "", cookies[0], 400)
	request("PATCH", solver, `{"base_url":"http://solver.internal:3000","proxy":"socks5://proxy.internal"}`, "", cookies[0], 400)
	saved := request("PATCH", solver, `{"enabled":true,"base_url":"http://solver.internal:3000/","api_key":"example-solver-key"}`, "", cookies[0], 200)
	resp := request("PATCH", pigeon, `{"enabled":true,"api_key":"example-platform-key"}`, "", cookies[0], 200)
	list := request("GET", platforms, "", "", cookies[0], 200)
	var settings []service.VerificationPlatform
	if json.Unmarshal(list.Body.Bytes(), &settings) != nil || len(settings) != 3 ||
		settings[0].Provider != "cloudflare-solver" || !settings[0].Enabled || !settings[0].HasAPIKey || settings[0].BaseURL != "http://solver.internal:3000" ||
		settings[1].Provider != "pigeonw" || !settings[1].Enabled || !settings[1].HasAPIKey || settings[1].BaseURL != "https://cloudflare.pigeonw.com" || settings[1].Balance != nil ||
		settings[2].Enabled || settings[2].HasAPIKey ||
		strings.Contains(list.Body.String()+resp.Body.String()+saved.Body.String(), "example-platform-key") ||
		strings.Contains(list.Body.String()+saved.Body.String(), "example-solver-key") {
		t.Fatal("unexpected public platform configuration", list.Body.String())
	}
	request("DELETE", solver+"/credential", `{}`, "", cookies[0], 400)
	request("DELETE", solver+"/credential", `{"revision":1}`, "", cookies[0], 409)
	cleared := request("DELETE", solver+"/credential", `{"revision":2}`, "", cookies[0], 200)
	var solverSettings service.VerificationPlatform
	if json.Unmarshal(cleared.Body.Bytes(), &solverSettings) != nil || solverSettings.Enabled || solverSettings.HasAPIKey || solverSettings.BaseURL != "http://solver.internal:3000" {
		t.Fatal("clearing the Cloudflare Solver key should keep its address", cleared.Body.String())
	}
	for _, body := range []string{`{"revision":2}`, `{"revision":3}`} {
		cleared := request("DELETE", pigeon+"/credential", body, "", cookies[0], 200)
		var p service.VerificationPlatform
		if json.Unmarshal(cleared.Body.Bytes(), &p) != nil || p.Revision != 3 || p.Enabled || p.HasAPIKey || p.Balance != nil {
			t.Fatal("clearing should be idempotent and disable the provider")
		}
	}
	request("DELETE", session, "", "https://panel.example", cookies[0], 204)
	request("GET", overview, "", "", cookies[0], 401)
}

func TestLocalWorkspaceChecksHostAndPeer(t *testing.T) {
	h := New(testRunner(t), "")
	for _, tc := range []struct {
		host, peer, forward string
		want                int
	}{
		{"localhost:8080", "127.0.0.1:1000", "", 200},
		{"panel.example", "127.0.0.1:1000", "", 403},
		{"localhost:8080", "192.0.2.2:1000", "", 403},
		{"localhost:8080", "127.0.0.1:1000", "192.0.2.2", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+tc.host+"/api/v1/sites", nil)
		r.RemoteAddr = tc.peer
		r.Header.Set("X-Forwarded-For", tc.forward)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("host %s peer %s: %d", tc.host, tc.peer, w.Code)
		}
	}
}

func TestAccountRemoteUserIDEdits(t *testing.T) {
	runner := testRunner(t)
	site, err := runner.AddSite(t.Context(), "test", "https://example.invalid", "UTC", "20 8 * * *", 20, false, "")
	if err != nil {
		t.Fatal(err)
	}
	h := New(runner, "")
	path := "/api/v1/sites/" + site.ID + "/accounts"
	request := func(method, body string, want int) service.Account {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:3000"
		r.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, r)
		if response.Code != want {
			t.Fatalf("%s: HTTP %d, want %d", method, response.Code, want)
		}
		var a service.Account
		if want < 300 {
			if err := json.Unmarshal(response.Body.Bytes(), &a); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	request("POST", `{"name":"account","token":"fixture","remote_user_id":0}`, 400)
	created := request("POST", `{"name":"account","token":"fixture","remote_user_id":"9007199254740993"}`, 201)
	if created.RemoteUserID != 9007199254740993 || created.Version != 1 || created.NextDue == nil {
		t.Fatalf("unexpected created account ID or version: %d v%d", created.RemoteUserID, created.Version)
	}
	path += "/" + created.ID
	for _, bad := range []string{`-1`, `0`, `1.5`, `"1e2"`, `"9223372036854775808"`, `"name"`, `true`} {
		request("PATCH", `{"remote_user_id":`+bad+`}`, 400)
	}
	for _, tc := range []struct {
		body    string
		id      int64
		version int
	}{
		{`{"name":"renamed"}`, 9007199254740993, 1},
		{`{"remote_user_id":9007199254740993}`, 9007199254740993, 1},
		{`{"remote_user_id":42}`, 42, 2},
		{`{"remote_user_id":null}`, 0, 3},
		{`{"remote_user_id":null}`, 0, 3},
	} {
		a := request("PATCH", tc.body, 200)
		if a.RemoteUserID != tc.id || a.Version != tc.version || a.NextDue == nil || *a.NextDue != *created.NextDue {
			t.Fatalf("unexpected edited account ID, version or schedule: %d v%d %v", a.RemoteUserID, a.Version, a.NextDue)
		}
	}
}

func TestOverviewNewAPIRollover(t *testing.T) {
	w := testRunner(t)
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	w.Store.Now = func() time.Time { return now }
	ctx := t.Context()
	site, err := w.AddSite(ctx, "east", "https://east.invalid", "Asia/Shanghai", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	next := now.Add(15 * time.Minute).Unix()
	var waitingID string
	for _, tc := range []struct {
		name   string
		config *string
		next   *int64
	}{
		{"waiting", new(`{"waiting":true}`), &next},
		{"claimed", new(`{"waiting":true}`), nil},
		{"consumed", new(`{"last_signed_at":123}`), &next},
		{"ordinary", nil, &next},
	} {
		a, err := w.CreateAccount(ctx, site.ID, tc.name, "", 0, "", service.AccountTokens{Token: "synthetic-" + tc.name})
		if err != nil {
			t.Fatal(err)
		}
		if tc.name == "waiting" {
			waitingID = a.ID
		}
		_, err = w.DB.ExecContext(ctx, `INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,verify_config,next_try_at,created_at,updated_at)
			VALUES(?,'2026-12-01',?,'scheduled','verifying',?,?,?,?)`, a.ID, site.Timezone, tc.config, tc.next, now.Unix(), now.Unix())
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := (server{runner: w}).snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view := snapshot.Sites[0]
	if len(view.Today) != 4 || view.Today[waitingID] != "verifying" || len(view.TodayRetries) != 1 || view.TodayRetries[waitingID] != next {
		t.Fatal("incorrect rollover status", view.Today, view.TodayRetries)
	}
}

func TestOverviewUsesSiteLocalDaysAndPagesHistory(t *testing.T) {
	w := testRunner(t)
	now := time.Date(2026, 10, 3, 20, 0, 0, 0, time.UTC)
	w.Store.Now = func() time.Time { return now }
	s := server{runner: w}
	ctx := t.Context()
	seed := func(name, zone string) (service.Site, service.Account) {
		t.Helper()
		site, err := w.AddSite(ctx, name, "https://"+name+".invalid", zone, "0 8 * * *", 0, false, "")
		if err != nil {
			t.Fatal(err)
		}
		account, err := w.CreateAccount(ctx, site.ID, "primary", "", 0, "", service.AccountTokens{Token: "synthetic-" + name})
		if err != nil {
			t.Fatal(err)
		}
		return site, account
	}
	insert := func(a service.Account, day, state, zone string) {
		t.Helper()
		_, err := w.DB.ExecContext(ctx, "INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,?,?,'scheduled',?,?,?)", a.ID, day, zone, state, now.Unix(), now.Unix())
		if err != nil {
			t.Fatal(err)
		}
	}
	east, a := seed("east", "Asia/Shanghai")
	west, b := seed("west", "America/New_York")
	c, err := w.CreateAccount(ctx, east.ID, "secondary", "", 0, "", service.AccountTokens{Token: "synthetic-east-2"})
	if err != nil {
		t.Fatal(err)
	}
	insert(a, "2026-10-04", "signed", east.Timezone)
	insert(c, "2026-10-04", "needs_action", east.Timezone)
	insert(b, "2026-10-03", "failed", west.Timezone)
	for d := 1; d <= 35; d++ {
		insert(b, now.AddDate(0, 0, -d).Format(time.DateOnly), "confirmed", west.Timezone)
	}
	old := now.AddDate(0, 0, -35)
	for _, offset := range []int64{0, 120, 60} {
		_, err := w.DB.ExecContext(ctx, `INSERT INTO attempts(run_id,step,credential_version,started_at)
			SELECT id,'verify',1,? FROM runs WHERE account_id=? AND target_day=?`, old.Unix()+offset, b.ID, old.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Activity[6] != (activity{Total: 3, Completed: 1, Failed: 1, Attention: 1}) || snapshot.Activity[0] != (activity{Total: 1, Completed: 1}) ||
		snapshot.Sites[0].Today[a.ID] != "signed" || snapshot.Sites[0].Today[c.ID] != "needs_action" || snapshot.Sites[1].Today[b.ID] != "failed" {
		t.Fatalf("unexpected overview %+v", snapshot.Activity)
	}
	lastRunAt := snapshot.Sites[1].Accounts[0].LastRunAt
	if snapshot.Sites[0].Accounts[0].LastRunAt != nil || lastRunAt == nil || *lastRunAt != old.Unix()+120 {
		t.Fatal("last run must reflect the latest actual attempt across all dates")
	}
	h := New(w, "")
	type historyPage struct {
		Items []checkin.Run `json:"items"`
		Total int           `json:"total"`
		More  bool          `json:"has_more"`
	}
	read := func(query string, wantStatus int) historyPage {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/v1/runs?site_id="+west.ID+query, nil)
		r.RemoteAddr = "127.0.0.1:3000"
		res := httptest.NewRecorder()
		h.ServeHTTP(res, r)
		var p historyPage
		if res.Code != wantStatus {
			t.Fatalf("runs query %q returned HTTP %d, want %d", query, res.Code, wantStatus)
		}
		if wantStatus != 200 {
			return p
		}
		if err := json.NewDecoder(res.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		for _, row := range p.Items {
			if row.SiteID != west.ID {
				t.Fatal("incorrect site filter")
			}
		}
		return p
	}
	first := read("", 200)
	failed := read("&state=failed&account_id="+b.ID+"&day=2026-10-03", 200)
	if failed.Total != 1 || len(failed.Items) != 1 || failed.Items[0].ID != snapshot.Sites[1].TodayRunIDs[b.ID] || failed.Items[0].State != "failed" {
		t.Fatalf("attention record and filtered history disagree: %+v", failed)
	}
	last := read("&offset=30", 200)
	if first.Total != 36 || len(first.Items) != 30 || !first.More || last.Total != 36 || len(last.Items) != 6 || last.More || first.Items[29].ID == last.Items[0].ID {
		t.Fatalf("invalid history pages %v %v", first, last)
	}
	for _, tc := range []struct {
		query       string
		total, size int
		more        bool
	}{
		{"&limit=10&offset=10", 36, 10, true},
		{"&state=confirmed&limit=10&offset=30", 35, 5, false},
		{"&limit=10&offset=36", 36, 0, false},
		{"&limit=100&account_id=" + b.ID + "&day=2026-10-03", 1, 1, false},
		{"&account_id=" + a.ID, 0, 0, false},
	} {
		p := read(tc.query, 200)
		if p.Total != tc.total || len(p.Items) != tc.size || p.More != tc.more || p.Items == nil {
			t.Fatalf("query %q returned %+v", tc.query, p)
		}
	}
	for _, query := range []string{"&limit=0", "&limit=-1", "&limit=101", "&limit=ten", "&offset=-1", "&day=bad", "&state=bogus"} {
		read(query, 400)
	}
}
