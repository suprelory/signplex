package checkin

import (
	"fmt"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestQuotaRewardSnapshotsAndLegacyHistory(t *testing.T) {
	var probes, posts atomic.Int32
	var published atomic.Value
	published.Store("500000")
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status" && r.Method == "GET":
			if r.Header.Get("Authorization") != "" || r.Header.Get("New-Api-User") != "" {
				t.Error("rate lookup sent account credentials")
			}
			probes.Add(1)
			fmt.Fprintf(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":%s}}`, published.Load())
		case r.URL.Path == "/prefix/api/user/checkin" && r.Method == "POST":
			posts.Add(1)
			receipt(w, today, 7)
		case r.URL.Path == "/prefix/api/user/checkin":
			status(w, false)
		case r.URL.Path == "/prefix/api/user/self" && r.Method == "GET":
			fmt.Fprint(w, `{"success":true,"data":{"quota":1}}`)
		default:
			t.Errorf("unexpected reward request %s", r.URL.Path)
		}
	})
	ctx := t.Context()
	a := f.account(t, "work", "token")
	fresh := runOne(t, f.Runner, a)
	if fresh.RewardSource != quotaUSD || fresh.RewardValue == nil || *fresh.RewardValue != "0.000014" || probes.Load() != 1 {
		t.Fatalf("fresh reward %+v, probes %d", fresh, probes.Load())
	}
	published.Store("2.5")
	legacy := []struct {
		day, state   string
		quota        *int64
		want, source string
	}{
		{"2026-11-26", "confirmed", new(int64(math.MaxInt64)), "3689348814741910322.800000", "current_rate_usd"},
		{"2026-11-25", "already_signed", new(int64(3)), "1.200000", "current_rate_usd"},
		{"2026-11-24", "signed", new(int64(0)), "0", quotaUSD},
		{"2026-11-23", "already_signed", nil, "", ""},
		{"2026-11-22", "verifying", new(int64(9)), "", ""},
	}
	for _, tc := range legacy {
		_, err := f.DB.ExecContext(ctx, `INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,reward_quota,created_at,updated_at)
			VALUES(?,?,'UTC','scheduled',?,?,0,0)`, a.ID, tc.day, tc.state, tc.quota)
		if err != nil {
			t.Fatal(err)
		}
	}
	page, err := f.HistoryPage(ctx, HistoryFilter{}, 30, 0)
	rows := page.Items
	if err != nil || len(rows) != 1+len(legacy) || probes.Load() != 2 {
		t.Fatalf("history rows %d, probes %d, err %v", len(rows), probes.Load(), err)
	}
	if r := rows[0]; r.RewardValue == nil || *r.RewardValue != *fresh.RewardValue || r.RewardSource != quotaUSD {
		t.Fatalf("published rate change repriced stored reward %+v", r)
	}
	for i, tc := range legacy {
		r := rows[i+1]
		if r.Day != tc.day || r.RewardSource != tc.source || (r.RewardValue == nil) != (tc.want == "") || (r.RewardValue != nil && *r.RewardValue != tc.want) {
			t.Errorf("unexpected legacy reward for %s: %+v", tc.day, r)
		}
	}
	detail, err := f.History(ctx, "", "", "", rows[1].ID)
	if err != nil || len(detail) != 1 || detail[0].RewardValue == nil || *detail[0].RewardValue != legacy[0].want || probes.Load() != 2 {
		t.Fatalf("history detail %+v, err %v", detail, err)
	}

	// An upgrade can also find a completed task for today when run or verified again.
	if _, err := f.DB.ExecContext(ctx, "UPDATE runs SET reward_value=NULL,reward_source=NULL WHERE id=?", fresh.ID); err != nil {
		t.Fatal(err)
	}
	replay, err := f.Execute(ctx, "", a.ID, false)
	if err != nil || replay.NewlySigned != 0 || replay.NewRewardUSD == nil || *replay.NewRewardUSD != "0" || replay.Accounts[0].RewardSource != "current_rate_usd" {
		t.Fatalf("replay %+v, err %v", replay, err)
	}
	verified, err := f.Verify(ctx, fresh.ID)
	if err != nil || verified.RewardSource != "current_rate_usd" || verified.RewardValue == nil || *verified.RewardValue != "2.800000" || posts.Load() != 1 || probes.Load() != 2 {
		t.Fatalf("verify %+v, probes %d, posts %d, err %v", verified, probes.Load(), posts.Load(), err)
	}
}

func TestHistoryPageRateRequests(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		source, value string
	}{
		{"success", http.StatusOK, "current_rate_usd", "3.500000"},
		{"outage", http.StatusServiceUnavailable, "quota", "7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/api/status" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				requests.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":2}}`)
			})
			ctx := t.Context()
			a := f.account(t, "test", "token")
			_, err := f.DB.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
				VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<89
			)
			INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,reward_quota,reward_value,reward_source,created_at,updated_at)
			SELECT ?,date(?,'-'||i||' days'),'UTC','scheduled','signed',7,
				CASE WHEN i<30 THEN '1.000000' END,CASE WHEN i<30 THEN 'quota_usd' END,0,0 FROM n`, a.ID, today)
			if err != nil {
				t.Fatal(err)
			}
			page := func(offset int, source, value string, calls int32) {
				t.Helper()
				p, err := f.HistoryPage(ctx, HistoryFilter{}, 30, offset)
				if err != nil || len(p.Items) != 30 || requests.Load() != calls {
					t.Fatalf("offset %d: %d rows, %d requests, %v", offset, len(p.Items), requests.Load(), err)
				}
				for _, r := range p.Items {
					if r.RewardSource != source || r.RewardValue == nil || *r.RewardValue != value {
						t.Fatalf("unexpected price for %s: %s, %v", r.Day, r.RewardSource, r.RewardValue)
					}
				}
			}
			page(0, quotaUSD, "1.000000", 0)
			page(30, tc.source, tc.value, 1)
			page(60, tc.source, tc.value, 1)
			var unchanged int
			err = f.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE reward_quota=7 AND reward_value IS NULL AND reward_source IS NULL`).Scan(&unchanged)
			if err != nil || unchanged != 60 {
				t.Fatalf("original unpriced receipts: %d, %v", unchanged, err)
			}
		})
	}
}

func TestUnpricedQuotaStillSigns(t *testing.T) {
	var probes atomic.Int32
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			probes.Add(1)
			fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false,"quota_per_unit":{"invalid":true}}}`)
		case r.Method == "POST":
			receipt(w, today, 7)
		default:
			status(w, false)
		}
	})
	a := f.account(t, "work", "token")
	b, err := f.Execute(t.Context(), "", a.ID, false)
	if err != nil || b.Completed != 1 || b.NewlySigned != 1 || b.NewQuota != 7 || b.NewRewardUSD != nil || probes.Load() != 1 {
		t.Fatalf("unpriced batch %+v, probes %d, err %v", b, probes.Load(), err)
	}
	r := b.Accounts[0]
	if r.RewardValue == nil || *r.RewardValue != "7" || r.RewardSource != "quota" {
		t.Fatalf("missing original quota %+v", r)
	}
}

func TestBatchTotalsOnlyNewUSDRewards(t *testing.T) {
	runs := []Run{
		{SiteID: "east", SiteKind: "new-api", State: "signed", NewlySigned: true, Reward: new(int64(7)), RewardSource: quotaUSD, RewardValue: new("0.000014")},
		{SiteID: "west", SiteKind: "new-api", State: "signed", NewlySigned: true, Reward: new(int64(7)), RewardSource: quotaUSD, RewardValue: new("2.800000")},
		{SiteID: "east", SiteKind: "new-api", State: "confirmed", Reward: new(int64(7)), RewardSource: quotaUSD, RewardValue: new("0.000014")},
		{SiteID: "router", SiteKind: "anyrouter", State: "signed", NewlySigned: true, Reward: new(int64(42)), RewardSource: quotaUSD, RewardValue: new("0.000084")},
		{SiteID: "custom", SiteKind: "sub2api", State: "signed", NewlySigned: true, RewardValue: new("2 积分")},
		{SiteID: "panel", SiteKind: "sub2api", State: "signed", NewlySigned: true, RewardSource: "sub2api_usd", RewardValue: new("0.25")},
		{SiteID: "panel", SiteKind: "sub2api", State: "signed", NewlySigned: true, RewardValue: new("5e-1")},
	}
	b := summarize(runs)
	if b.NewRewardUSD == nil || *b.NewRewardUSD != "3.550098" || *b.Sites["east"].NewRewardUSD != "0.000014" || *b.Sites["west"].NewRewardUSD != "2.8" || *b.Sites["router"].NewRewardUSD != "0.000084" || *b.Sites["panel"].NewRewardUSD != "0.75" {
		t.Fatalf("priced batch %+v", b)
	}
	runs[0].RewardValue, runs[0].RewardSource = new("7"), "quota"
	b = summarize(runs)
	if b.NewRewardUSD != nil || b.Sites["east"].NewRewardUSD != nil || b.Sites["west"].NewRewardUSD == nil {
		t.Fatalf("incomplete batch %+v", b)
	}
	for _, kind := range []string{"anyrouter", "sub2api"} {
		b = summarize([]Run{{SiteKind: kind, State: "signed", NewlySigned: true}})
		if b.NewRewardUSD != nil {
			t.Fatalf("missing %s reward was counted as zero: %+v", kind, b)
		}
	}
}
