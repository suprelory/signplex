package api

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"signplex/internal/store"
)

type countedOverviewQueries struct {
	store.Queryer
	count int
}

func (q *countedOverviewQueries) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.count++
	return q.Queryer.QueryContext(ctx, query, args...)
}

func (q *countedOverviewQueries) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.count++
	return q.Queryer.QueryRowContext(ctx, query, args...)
}

func TestOverviewBatchesSitesAcrossDateLine(t *testing.T) {
	w := testRunner(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	read := func(want int) overview {
		t.Helper()
		var result overview
		err := w.Read(ctx, func(tx *sql.Tx) error {
			q := &countedOverviewQueries{Queryer: tx}
			if err := result.load(ctx, q, now); err != nil {
				return err
			}
			if q.count != want {
				t.Fatalf("got %d queries, want %d", q.count, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if o := read(3); o.Sites == nil || len(o.Sites) != 0 || o.Proxies == nil || o.Balances == nil {
		t.Fatal("empty workspace must retain non-null collections")
	}
	exec := func(query string) {
		t.Helper()
		if _, err := w.DB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES
		('empty','Z','https://empty.invalid','Pacific/Kiritimati','0 8 * * *')`)
	if v := read(5).Sites[0]; v.Accounts == nil || len(v.Accounts) != 0 || v.Today == nil {
		t.Fatalf("empty site: %+v", v)
	}
	// The west sees Jan 1 and the east Jan 3. Both ends of the nine-day
	// range contain runs which are outside the other site's local week.
	exec(`INSERT INTO sites(id,name,base_url,timezone,default_cron,kind) VALUES
		('w','A','https://w.invalid','Etc/GMT+12','0 8 * * *','new-api'),
		('e','A','https://e.invalid','Pacific/Kiritimati','0 8 * * *','custom-http');
		INSERT INTO custom_http_checkin_configs(site_id,config) VALUES('e','{}');
		INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES
		('ew','e','Z',X'00',X'00'),('ea','e','A',X'00',X'01'),('wa','w','A',X'00',X'00');
		INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,next_try_at,verify_config,created_at,updated_at) VALUES
		(1,'wa','2025-12-26','UTC','manual','confirmed',NULL,NULL,0,0),
		(2,'wa','2026-01-01','UTC','manual','verifying',100,'{"waiting":true}',0,0),
		(3,'wa','2026-01-03','UTC','manual','failed',NULL,NULL,0,0),
		(4,'ea','2025-12-26','UTC','manual','signed',NULL,NULL,0,0),
		(5,'ea','2025-12-28','UTC','manual','expired',NULL,NULL,0,0),
		(6,'ea','2026-01-03','UTC','manual','failed',200,NULL,0,0),
		(7,'ew','2026-01-03','UTC','manual','failed',NULL,NULL,0,0),
		(8,'ew','2026-01-01','UTC','manual','already_signed',NULL,NULL,0,0)`)
	o := read(5)
	if len(o.Sites) != 3 || o.Sites[0].ID != "e" || o.Sites[1].ID != "w" || o.Sites[2].ID != "empty" {
		t.Fatal("site order changed")
	}
	east, west := o.Sites[0], o.Sites[1]
	if len(east.Accounts) != 2 || east.Accounts[0].ID != "ea" || east.Accounts[1].ID != "ew" || len(west.Accounts) != 1 {
		t.Fatal("account grouping or order changed")
	}
	want := [7]activity{0: {Total: 2, Completed: 1, Attention: 1}, 4: {Total: 1, Completed: 1}, 6: {Total: 3, Failed: 1}}
	if o.Activity != want || west.Today["wa"] != "verifying" || west.TodayRunIDs["wa"] != 2 || west.TodayRetries["wa"] != 100 ||
		east.Today["ea"] != "failed" || east.TodayRunIDs["ea"] != 6 || east.TodayRetries["ea"] != 200 || len(east.TodayRetries) != 1 {
		t.Fatalf("activity=%+v west=%+v east=%+v", o.Activity, west, east)
	}
}
