package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
	"signplex/internal/store"
)

func testRunner(t *testing.T) checkin.Runner {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	return checkin.Runner{Config: service.Config{Store: db}}
}

func TestEmbeddedWorkspaceAndAdminSession(t *testing.T) {
	h := New(testRunner(t), "test-admin")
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

	const session = "/api/v1/session"
	const overview = "/api/v1/overview"
	request("GET", overview, "", "", nil, 401)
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

func TestOverviewUsesSiteLocalDaysAndPagesHistory(t *testing.T) {
	w := testRunner(t)
	now := time.Date(2026, 10, 3, 20, 0, 0, 0, time.UTC)
	w.Store.Now = func() time.Time { return now }
	s := server{w}
	ctx := t.Context()
	seed := func(name, zone string) (service.Site, service.Account) {
		t.Helper()
		site, err := w.AddSite(ctx, name, "https://"+name+".invalid", zone, "0 8 * * *", false)
		if err != nil {
			t.Fatal(err)
		}
		account, err := w.AddAccount(ctx, site.ID, "primary", "synthetic-"+name, "")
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
	insert(a, "2026-10-04", "signed", east.Timezone)
	insert(b, "2026-10-03", "failed", west.Timezone)
	for d := 1; d <= 35; d++ {
		insert(b, now.AddDate(0, 0, -d).Format(time.DateOnly), "confirmed", west.Timezone)
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Activity[6] != (activity{2, 1}) || snapshot.Activity[0] != (activity{1, 1}) || snapshot.Sites[0].Today[a.ID] != "signed" || snapshot.Sites[1].Today[b.ID] != "failed" {
		t.Fatalf("unexpected overview %+v", snapshot.Activity)
	}
	h := New(w, "")
	read := func(query string) (ids []int64, more bool) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/v1/runs?site_id="+west.ID+query, nil)
		r.RemoteAddr = "127.0.0.1:3000"
		res := httptest.NewRecorder()
		h.ServeHTTP(res, r)
		var p struct {
			Items []checkin.Run `json:"items"`
			More  bool          `json:"has_more"`
		}
		if res.Code != 200 {
			t.Fatal(res.Code)
		}
		if err := json.NewDecoder(res.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		for _, row := range p.Items {
			if row.SiteID != west.ID {
				t.Fatal("incorrect site filter")
			}
			ids = append(ids, row.ID)
		}
		return ids, p.More
	}
	first, more := read("")
	last, tail := read("&offset=30")
	if len(first) != 30 || !more || len(last) != 6 || tail || first[29] == last[0] {
		t.Fatalf("invalid history pages %v %v", first, last)
	}
}
