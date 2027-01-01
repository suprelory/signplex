package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/notification"
	"signplex/internal/service"
)

type deletionFixture struct {
	checkin.Runner
	site, other   service.Site
	account, peer service.Account
	outside       service.Account
}

func newDeletionFixture(t *testing.T) deletionFixture {
	t.Helper()
	f := deletionFixture{Runner: testRunner(t)}
	f.Now = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	var err error
	f.site, err = f.AddSite(t.Context(), "remove", "https://remove.invalid", "UTC", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	f.other, err = f.AddSite(t.Context(), "keep", "https://keep.invalid", "UTC", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		site string
		name string
		to   *service.Account
	}{{f.site.ID, "remove", &f.account}, {f.site.ID, "peer", &f.peer}, {f.other.ID, "outside", &f.outside}} {
		*entry.to, err = f.CreateAccount(t.Context(), entry.site, entry.name, "", 0, "", service.AccountTokens{Token: "credential-" + entry.name})
		if err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f deletionFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f deletionFixture) count(t *testing.T, want int, query string, args ...any) {
	t.Helper()
	var count int
	if err := f.DB.QueryRowContext(t.Context(), query, args...).Scan(&count); err != nil || count != want {
		t.Fatalf("%s: count=%d, want=%d, err=%v", query, count, want, err)
	}
}

func (f deletionFixture) request(t *testing.T, handler http.Handler, path, origin string, want int) {
	t.Helper()
	r := httptest.NewRequest(http.MethodDelete, "http://localhost/api/v1"+path, nil)
	r.RemoteAddr = "127.0.0.1:4321"
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("DELETE %s: HTTP %d, want %d: %s", path, w.Code, want, w.Body.String())
	}
	if want == http.StatusNoContent && w.Body.Len() != 0 {
		t.Fatal("204 must not include a response body")
	}
}

func (f deletionFixture) checkForeignKeys(t *testing.T) {
	t.Helper()
	rows, err := f.DB.QueryContext(t.Context(), "PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("invalid foreign keys", rows.Err())
	}
}

func TestDeletionAuthorizationAndAccountScope(t *testing.T) {
	f := newDeletionFixture(t)
	handler := New(f.Runner, "")
	secure := New(f.Runner, "admin-token")
	sitePath := "/sites/" + f.site.ID
	accountPath := sitePath + "/accounts/" + f.account.ID
	for _, path := range []string{sitePath, accountPath} {
		f.request(t, secure, path, "", 401)
		f.request(t, handler, path, "https://different.invalid", 403)
	}
	for _, path := range []string{
		"/sites/missing", sitePath + "/accounts/missing",
		"/sites/missing/accounts/" + f.account.ID,
		"/sites/" + f.other.ID + "/accounts/" + f.account.ID,
	} {
		f.request(t, handler, path, "", 404)
	}
	if err := f.DeleteAccount(t.Context(), f.other.ID, f.account.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("service accepted mismatched site: %v", err)
	}
	f.count(t, 3, "SELECT COUNT(*) FROM accounts")
	f.request(t, handler, accountPath, "", 204)
	f.request(t, handler, accountPath, "", 404)
	f.count(t, 1, "SELECT COUNT(*) FROM accounts WHERE site_id=?", f.site.ID)
	f.request(t, handler, sitePath, "", 204)
	f.request(t, handler, sitePath, "", 404)
	f.count(t, 1, "SELECT COUNT(*) FROM accounts WHERE site_id=?", f.other.ID)
	// An empty site can be deleted too.
	f.request(t, handler, "/sites/"+f.other.ID+"/accounts/"+f.outside.ID, "", 204)
	f.request(t, handler, "/sites/"+f.other.ID, "", 204)
	f.checkForeignKeys(t)
}

func (f deletionFixture) history(t *testing.T) {
	t.Helper()
	for i, a := range []service.Account{f.account, f.peer, f.outside} {
		id := i + 1
		f.exec(t, `INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at)
 VALUES(?,?,'2026-11-29','UTC','manual','pending',1,1)`, id, a.ID)
		f.exec(t, `INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at) VALUES(?,'status',1,1,2)`, id)
		f.exec(t, `INSERT INTO verification_tasks(run_id,provider,platform_name,started_at,finished_at,result_code) VALUES(?,'pigeonw','PigeonW',1,2,'solved')`, id)
		f.exec(t, `INSERT INTO account_balances(account_id,credential_version,usd,rate_source,reason) VALUES(?,1,'1.25','site','')`, a.ID)
		f.exec(t, `INSERT INTO sub2api_sessions(account_id,refresh_box) VALUES(?,X'1234')`, a.ID)
		f.exec(t, `INSERT INTO anyrouter_sessions(account_id,updated_at) VALUES(?,1)`, a.ID)
		f.exec(t, `INSERT INTO agentrouter_sessions(account_id,session_box) VALUES(?,X'1234')`, a.ID)
	}
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at)
 VALUES('channel','webhook','test',1,'{"site_scope":"all","site_ids":[],"triggers":["manual"],"events":["batch.summary","run.alert","run.recovered"]}','test',1)`)
	f.exec(t, `INSERT INTO notification_batches(id,trigger,created_at,deadline_at) VALUES('mixed','manual',1,2)`)
	f.exec(t, `INSERT INTO notification_batch_targets(batch_id,channel_id,routing_epoch,filters_json)
 SELECT 'mixed',id,routing_epoch,filters_json FROM notification_channels`)
	for i, a := range []service.Account{f.account, f.peer, f.outside} {
		id := i + 1
		snapshot, err := json.Marshal(notification.RunView{ID: int64(id), SiteID: a.SiteID, Site: "test", Account: a.Name, Day: "2026-11-29", Timezone: "UTC", Kind: "new-api"})
		if err != nil {
			t.Fatal(err)
		}
		f.exec(t, `INSERT INTO notification_batch_members(run_id,batch_id,site_id,display_snapshot) VALUES(?,'mixed',?,?)`, id, a.SiteID, string(snapshot))
	}
	f.exec(t, `UPDATE runs SET state='failed',reason='network',updated_at=2`)
	manager := notification.Manager{Config: f.Config}
	if err := manager.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Include dependent recovery messages and delivery attempts in the cleanup.
	f.exec(t, `UPDATE runs SET state='confirmed',reason='',updated_at=3`)
	if err := manager.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO notification_delivery_attempts(delivery_id,attempt_no,started_at,finished_at)
 SELECT id,1,1,2 FROM notification_deliveries`)
	f.count(t, 7, "SELECT COUNT(*) FROM notification_deliveries")
}

func TestDeletionCleansHistoryAndPreservesOtherAccounts(t *testing.T) {
	for _, site := range []bool{false, true} {
		t.Run(map[bool]string{false: "account", true: "site"}[site], func(t *testing.T) {
			f := newDeletionFixture(t)
			f.history(t)
			for _, table := range []string{"sub2api_checkin_configs", "custom_http_checkin_configs"} {
				f.exec(t, "INSERT INTO "+table+"(site_id,config) VALUES(?,'{}')", f.site.ID)
			}
			f.exec(t, `INSERT INTO site_icons(site_id,base_url,content_type,image,refresh_at) VALUES(?,?,'image/png',X'1234',1)`, f.site.ID, f.site.BaseURL)
			path := "/sites/" + f.site.ID
			want := 1
			if !site {
				path += "/accounts/" + f.account.ID
				want = 2
			}
			f.request(t, New(f.Runner, ""), path, "", 204)
			for _, table := range []string{"accounts", "runs", "attempts", "verification_tasks", "account_balances", "sub2api_sessions", "anyrouter_sessions", "agentrouter_sessions", "notification_batch_members"} {
				f.count(t, want, "SELECT COUNT(*) FROM "+table)
			}
			for _, table := range []string{"notification_deliveries", "notification_delivery_attempts", "notification_run_changes"} {
				f.count(t, want*2, "SELECT COUNT(*) FROM "+table)
			}
			for _, table := range []string{"sub2api_checkin_configs", "custom_http_checkin_configs", "site_icons"} {
				f.count(t, want-1, "SELECT COUNT(*) FROM "+table)
			}
			f.count(t, 0, "SELECT COUNT(*) FROM notification_deliveries WHERE kind='batch.summary'")
			f.count(t, 1, "SELECT COUNT(*) FROM accounts WHERE id=?", f.outside.ID)
			if !site {
				if err := f.DeleteSite(t.Context(), f.site.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.DeleteSite(t.Context(), f.other.ID); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"notification_batches", "notification_batch_targets", "notification_batch_members", "notification_run_changes", "notification_deliveries", "notification_delivery_attempts"} {
				f.count(t, 0, "SELECT COUNT(*) FROM "+table)
			}
			f.count(t, 1, "SELECT COUNT(*) FROM notification_channels")
			if err := (notification.Manager{Config: f.Config}).Materialize(t.Context()); err != nil {
				t.Fatal("deleted history blocked notification processing", err)
			}
			f.checkForeignKeys(t)
		})
	}
}

func TestDeletionRefusesActiveWorkAndAllowsExpiredLeases(t *testing.T) {
	for _, kind := range []string{"run", "anyrouter", "agentrouter", "sub2api", "notification"} {
		t.Run(kind, func(t *testing.T) {
			f := newDeletionFixture(t)
			f.history(t)
			until := f.Now().Add(time.Minute)
			switch kind {
			case "run":
				f.exec(t, "UPDATE runs SET lease_id='busy',lease_until=? WHERE account_id=?", until.Unix(), f.account.ID)
			case "anyrouter", "agentrouter":
				f.exec(t, "UPDATE "+kind+"_sessions SET owner='busy',lease_until=? WHERE account_id=?", until.Unix(), f.account.ID)
			case "sub2api":
				f.exec(t, "UPDATE sub2api_sessions SET refresh_owner='busy',lease_until_ms=? WHERE account_id=?", until.UnixMilli(), f.account.ID)
			case "notification":
				f.exec(t, "UPDATE notification_deliveries SET state='sending',lease_owner='busy',lease_until=? WHERE kind='batch.summary'", until.Unix())
			}
			handler := New(f.Runner, "")
			f.request(t, handler, "/sites/"+f.site.ID, "", 409)
			f.request(t, handler, "/sites/"+f.site.ID+"/accounts/"+f.account.ID, "", 409)
			f.count(t, 3, "SELECT COUNT(*) FROM accounts")
			f.count(t, 7, "SELECT COUNT(*) FROM notification_deliveries")
			f.Now = func() time.Time { return until }
			f.request(t, handler, "/sites/"+f.site.ID, "", 204)
			f.count(t, 1, "SELECT COUNT(*) FROM accounts")
			f.checkForeignKeys(t)
		})
	}
}

func TestSiteDeletionPreservesSummariesForOtherSubscriptions(t *testing.T) {
	f := newDeletionFixture(t)
	f.history(t)
	filters, err := json.Marshal(notification.Filters{SiteScope: "selected", SiteIDs: []string{f.other.ID}})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at)
 VALUES('other-channel','webhook','other',1,?,'other',1)`, string(filters))
	f.exec(t, `INSERT INTO notification_batch_targets(batch_id,channel_id,routing_epoch,filters_json)
 VALUES('mixed','other-channel',1,?)`, string(filters))
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,batch_id,payload,next_attempt_at,created_at)
 VALUES('other-summary','other-channel',1,'summary/mixed','batch.summary','mixed','{}',1,1)`)
	if err := f.DeleteSite(t.Context(), f.site.ID); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM notification_deliveries WHERE id='other-summary'")
	f.count(t, 3, "SELECT COUNT(*) FROM notification_deliveries")
	if err := f.DeleteSite(t.Context(), f.other.ID); err != nil {
		t.Fatal(err)
	}
	f.count(t, 0, "SELECT COUNT(*) FROM notification_deliveries")
	f.count(t, 0, "SELECT COUNT(*) FROM notification_batches")
	f.checkForeignKeys(t)
}

func TestDeletionRollsBackAllRelatedData(t *testing.T) {
	f := newDeletionFixture(t)
	f.history(t)
	f.exec(t, `CREATE TRIGGER reject_site_delete BEFORE DELETE ON sites BEGIN SELECT RAISE(ABORT,'test deletion failure'); END`)
	f.request(t, New(f.Runner, ""), "/sites/"+f.site.ID, "", 500)
	for _, table := range []string{"accounts", "runs", "attempts", "verification_tasks", "account_balances", "notification_batch_members"} {
		f.count(t, 3, "SELECT COUNT(*) FROM "+table)
	}
	f.count(t, 7, "SELECT COUNT(*) FROM notification_deliveries")
	f.count(t, 7, "SELECT COUNT(*) FROM notification_delivery_attempts")
	f.checkForeignKeys(t)
}

func TestSiteDeletionUpdatesNotificationSubscriptions(t *testing.T) {
	f := newDeletionFixture(t)
	manager := notification.Manager{Config: f.Config}
	for _, ids := range [][]string{{f.site.ID}, {f.site.ID, f.other.ID}, {f.other.ID}} {
		channel, err := manager.SaveChannel(t.Context(), "", notification.ChannelInput{
			Kind: new("webhook"), Name: new(strings.Join(ids, ",")), Enabled: new(true),
			SiteScope: new("selected"), SiteIDs: &ids,
			Destination: &notification.DestinationEdit{URL: new("https://receiver.invalid/hook")},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := manager.TestChannel(t.Context(), channel.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.DeleteSite(t.Context(), f.site.ID); err != nil {
		t.Fatal(err)
	}
	channels, err := manager.Channels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range channels {
		if c.SiteScope != "selected" {
			t.Fatal("deleting a site broadened subscription scope")
		}
		for _, id := range c.SiteIDs {
			if id != f.other.ID {
				t.Fatal("deleted site left in subscription", c.SiteIDs)
			}
		}
		if c.Name == f.site.ID && (c.Enabled || len(c.SiteIDs) != 0) {
			t.Fatal("empty subscription should be disabled", c)
		}
		if c.Name != f.site.ID && (!c.Enabled || len(c.SiteIDs) != 1) {
			t.Fatal("remaining subscription changed", c)
		}
		want := 2
		if c.Name == f.other.ID {
			want = 1
		}
		if c.Revision != want {
			t.Fatal("incorrect subscription revision", c.Revision, want)
		}
	}
	f.count(t, 2, "SELECT COUNT(*) FROM notification_deliveries WHERE kind='channel.test' AND state='canceled'")
	f.count(t, 1, "SELECT COUNT(*) FROM notification_deliveries WHERE kind='channel.test' AND state='pending'")
	f.checkForeignKeys(t)
}
