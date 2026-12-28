package service

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/storetest"
)

func proxyConfig(t *testing.T, dir string) Config {
	t.Helper()
	db, err := storetest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return Config{Store: db}
}

func fixtureLocator(c Config) *ProxyLocator {
	l := NewProxyLocator(c)
	l.geoURL, l.traceURL = "http://geo.invalid/geoip", "http://trace.invalid/trace"
	return l
}

func TestProxyLocationUpgradeCacheAndFallback(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	c := proxyConfig(t, dir)
	var primary, fallback atomic.Int32
	var mode atomic.Int32
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || !r.URL.IsAbs() || r.UserAgent() != "Location-Test" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected location request")
		}
		switch r.URL.Host {
		case "geo.invalid":
			primary.Add(1)
			switch mode.Load() {
			case 0:
				fmt.Fprint(w, `{"ip":"2001:db8::11","country_code":"jp","region":"Tokyo","city":"Tokyo"}`)
			case 1:
				fmt.Fprint(w, strings.Repeat("x", 33<<10))
			default:
				http.Error(w, "provider-specific detail", 429)
			}
		case "trace.invalid":
			fallback.Add(1)
			if mode.Load() == 1 {
				fmt.Fprint(w, "ip=198.51.100.22\nloc=US\ncolo=SFO\n")
			} else {
				http.Error(w, "provider-specific detail", 429)
			}
		default:
			t.Error("wrong location provider")
		}
	}))
	defer node.Close()
	p, err := c.SaveProxy(ctx, "", ProxyInput{Name: "old", URL: &node.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DB.Exec(`CREATE TABLE anyrouter_checkin_configs (
 site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE, config TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1);
DROP TRIGGER notification_run_result;
DROP INDEX runs_by_state_day;
ALTER TABLE runs DROP COLUMN execution_count; ALTER TABLE runs DROP COLUMN retry_not_before;
ALTER TABLE attempts DROP COLUMN execution_no; ALTER TABLE attempts DROP COLUMN trigger_mode; ALTER TABLE attempts DROP COLUMN config_revision; ALTER TABLE attempts DROP COLUMN request_config; ALTER TABLE attempts DROP COLUMN network_cause;
DROP TABLE history_cleanup_items; DROP TABLE history_cleanup_jobs; DROP TABLE history_cleanup_settings; DROP INDEX runs_cleanup_date;
DROP TRIGGER remember_run_id; ALTER TABLE settings DROP COLUMN last_run_id;
DROP TABLE notification_delivery_attempts; DROP TABLE notification_deliveries; DROP TABLE notification_run_changes;
DROP TABLE notification_batch_targets; DROP TABLE notification_batch_members; DROP TABLE notification_batches;
DROP TABLE notification_channels; DROP TABLE notification_rate_limits;
DROP TRIGGER balance_proxy_changed; DROP TRIGGER balance_site_proxy_changed; DROP TRIGGER balance_account_changed;
DROP TABLE custom_http_checkin_configs; ALTER TABLE accounts DROP COLUMN custom_credential_fields; ALTER TABLE attempts DROP COLUMN method;
DROP TABLE account_balances; ALTER TABLE accounts DROP COLUMN balance_revision;
DROP TABLE verification_tasks; DROP TABLE verification_platforms; ALTER TABLE attempts DROP COLUMN response_detail; ALTER TABLE runs DROP COLUMN receipt_quota;
ALTER TABLE attempts DROP COLUMN challenge; DROP TABLE proxy_locations; PRAGMA user_version=11`); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c = proxyConfig(t, dir)
	if _, err := c.SetUserAgent(ctx, "Location-Test"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	c.Now = func() time.Time { return now }
	l := fixtureLocator(c)
	list, err := Proxies(ctx, c.DB)
	if err != nil || len(list) != 1 || list[0] != p || primary.Load() != 0 {
		t.Fatal("v11 upgrade did not preserve the unmeasured node", err)
	}
	first, err := l.Refresh(ctx, p.ID, p.Revision, false)
	if err != nil || first.ExitIP != "2001:db8::11" || first.CountryCode != "JP" || first.City != "Tokyo" || first.Source != "ip_sb" ||
		first.ObservedAt != now.Unix() || first.RefreshAt != now.Add(24*time.Hour).Unix() || fallback.Load() != 0 {
		t.Fatalf("first location %+v, err %v", first, err)
	}
	c.Close()
	c = proxyConfig(t, dir)
	c.Now = func() time.Time { return now }
	l = fixtureLocator(c)
	renamed, err := c.SaveProxy(ctx, p.ID, ProxyInput{Name: "renamed", Revision: &p.Revision})
	if err != nil || renamed.Location == nil || *renamed.Location != *first {
		t.Fatalf("rename lost cache %+v %v", renamed, err)
	}
	cached, err := l.Refresh(ctx, p.ID, renamed.Revision, false)
	if err != nil || *cached != *first || primary.Load() != 1 {
		t.Fatal("restart/name change did not reuse cache", err)
	}
	now = now.Add(time.Minute)
	mode.Store(1)
	next, err := l.Refresh(ctx, p.ID, renamed.Revision, true)
	if err != nil || next.ExitIP != "198.51.100.22" || next.CountryCode != "US" || next.City != "" || next.Region != "" || next.Source != "cloudflare" {
		t.Fatalf("fallback mixed exit snapshots: %+v %v", next, err)
	}
	now = now.Add(25 * time.Hour)
	mode.Store(2)
	stale, err := l.Refresh(ctx, p.ID, renamed.Revision, false)
	if err != nil || stale.ProxyExit != next.ProxyExit || stale.ObservedAt != next.ObservedAt || stale.AttemptedAt != now.Unix() ||
		stale.ErrorCode != "rate_limit" || stale.RefreshAt != now.Add(15*time.Minute).Unix() {
		t.Fatalf("last observation lost: %+v %v", stale, err)
	}
	if _, err := l.Refresh(ctx, p.ID, renamed.Revision, false); err != nil || primary.Load() != 3 || fallback.Load() != 2 {
		t.Fatal("failed lookup was retried during cooldown", err)
	}
	replaced, err := c.SaveProxy(ctx, p.ID, ProxyInput{Name: "replacement", Revision: &renamed.Revision, URL: &node.URL})
	if err != nil || replaced.Location != nil {
		t.Fatal("replacement retained location", err)
	}
	unknown, err := l.Refresh(ctx, p.ID, replaced.Revision, false)
	if err != nil || unknown.ExitIP != "" || unknown.ObservedAt != 0 || unknown.ErrorCode == "" {
		t.Fatalf("new endpoint inherited the previous exit: %+v %v", unknown, err)
	}
}

func TestLocationLateResults(t *testing.T) {
	for _, change := range []string{"replace", "delete", "newer_probe"} {
		t.Run(change, func(t *testing.T) {
			c, ctx := proxyConfig(t, t.TempDir()), t.Context()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var calls atomic.Int32
			node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n == 1 {
					close(entered)
					<-release
				}
				fmt.Fprintf(w, `{"ip":"198.51.100.%d"}`, n)
			}))
			defer node.Close()
			defer unblock()
			p, err := c.SaveProxy(ctx, "", ProxyInput{Name: "p", URL: &node.URL})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func(id string) { _, err := fixtureLocator(c).Refresh(ctx, id, 1, true); done <- err }(p.ID)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("probe did not start")
			}
			switch change {
			case "delete":
				if err := c.DeleteProxy(ctx, p.ID); err != nil {
					t.Fatal(err)
				}
			case "replace":
				p, err = c.SaveProxy(ctx, p.ID, ProxyInput{Name: p.Name, URL: &node.URL})
				if err != nil {
					t.Fatal(err)
				}
			}
			if change != "delete" {
				if _, err := fixtureLocator(c).Refresh(ctx, p.ID, p.Revision, true); err != nil {
					t.Fatal(err)
				}
			}
			unblock()
			err = <-done
			want := map[string]error{"delete": sql.ErrNoRows, "replace": ErrProxyChanged}[change]
			if !errors.Is(err, want) {
				t.Fatalf("late probe error %v, want %v", err, want)
			}
			all, err := Proxies(ctx, c.DB)
			if err != nil {
				t.Fatal(err)
			}
			if change == "delete" {
				var n int
				if err := c.DB.QueryRow("SELECT count(*) FROM proxy_locations").Scan(&n); err != nil || len(all) != 0 || n != 0 {
					t.Fatal("deleted location survived", err)
				}
			} else if len(all) != 1 || all[0].Location == nil || all[0].Location.ExitIP != "198.51.100.2" || all[0].Location.CountryCode != "" {
				t.Fatalf("late or partial observation: %+v", all)
			}
		})
	}
}

func TestLocationLimitsParallelNodesAndSharesRequests(t *testing.T) {
	c, ctx := proxyConfig(t, t.TempDir()), t.Context()
	var calls, active, high atomic.Int32
	entered, release := make(chan bool, 8), make(chan bool)
	unblock := sync.OnceFunc(func() { close(release) })
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		n := active.Add(1)
		for old := high.Load(); n > old && !high.CompareAndSwap(old, n); old = high.Load() {
		}
		defer active.Add(-1)
		entered <- true
		<-release
		fmt.Fprint(w, `{"ip":"198.51.100.33"}`)
	}))
	defer node.Close()
	defer unblock()
	l := fixtureLocator(c)
	var nodes []Proxy
	for _, name := range []string{"a", "b", "c"} {
		p, err := c.SaveProxy(ctx, "", ProxyInput{Name: name, URL: &node.URL})
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, p)
	}
	done := make(chan error, 4)
	for _, p := range append(nodes, nodes[0]) {
		go func() { _, err := l.Refresh(ctx, p.ID, p.Revision, false); done <- err }()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent lookups did not start")
		}
	}
	unblock()
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 || high.Load() != 2 {
		t.Fatalf("requests %d, concurrent %d", calls.Load(), high.Load())
	}
}
