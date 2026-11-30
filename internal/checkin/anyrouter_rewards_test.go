package checkin

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/newapi"
	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/store"
)

func TestAnyRouterRewardUSDSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, usd, total, source string
		quota                              int64
		code                               int
		probes                             int32
	}{
		{"site rate", `{"quota_per_unit":1000000}`, "0.000042", "0.000042", "site", 42, 200, 1},
		{"integer precision", `{"quota_per_unit":2.5}`, "3689348814741910322.800000", "3689348814741910322.8", "site", math.MaxInt64, 200, 1},
		{"small reward", `{"quota_per_unit":1000000000}`, "0.000000001", "0.000000001", "site", 1, 200, 1},
		{"missing rate", `{}`, "0.000084", "0.000084", "anyrouter_default", 42, 200, 1},
		{"invalid rate", `{"quota_per_unit":0}`, "0.000084", "0.000084", "anyrouter_default", 42, 200, 1},
		{"unavailable metadata", `{}`, "0.000084", "0.000084", "anyrouter_default", 42, 503, 1},
		{"zero reward", `{}`, "0", "0", "", 0, 503, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, probes atomic.Int32
			var changed atomic.Bool
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix/api/status":
					probes.Add(1)
					if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("New-Api-User") != "" {
						t.Error("public rate request carried credentials or used the wrong method")
					}
					if changed.Load() {
						fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":1}}`)
						return
					}
					w.WriteHeader(tc.code)
					fmt.Fprintf(w, `{"success":true,"data":%s}`, tc.metadata)
				case "/prefix/api/user/self":
					if tc.quota == 0 {
						fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
					} else {
						fmt.Fprintf(w, `{"success":true,"data":{"id":71,"quota":%d}}`, tc.quota)
					}
				case "/prefix/api/user/checkin":
					if r.Method == "POST" {
						posts.Add(1)
						// The dated record is authoritative, including an explicit zero.
						receipt(w, today, 7)
					} else if posts.Load() == 0 {
						status(w, false)
					} else {
						status(w, true, map[string]any{"checkin_date": today, "quota_awarded": tc.quota})
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			})
			ctx := t.Context()
			a := f.tokenAccount(t)
			m := notificationManager(t, f)
			batch, err := f.Execute(ctx, "", a.ID, false)
			if err != nil || len(batch.Accounts) != 1 || batch.NewlySigned != 1 || batch.NewQuota != tc.quota || batch.NewRewardUSD == nil || *batch.NewRewardUSD != tc.total {
				t.Fatal(batch, err)
			}
			r := batch.Accounts[0]
			if r.State != "signed" || r.Reward == nil || *r.Reward != tc.quota || r.RewardSource != quotaUSD || r.RewardValue == nil || *r.RewardValue != tc.usd {
				t.Fatal(r)
			}
			if tc.quota != 0 {
				balance, err := service.CachedBalance(ctx, f.DB, a)
				if err != nil || balance.USD == nil || *balance.USD != tc.usd || balance.RateSource != tc.source {
					t.Fatal("balance did not reuse the reward rate", balance, err)
				}
			}
			if err := m.Materialize(ctx); err != nil {
				t.Fatal(err)
			}
			page, err := m.Deliveries(ctx, notification.DeliveryFilter{Limit: 10})
			if err != nil || len(page.Items) != 1 {
				t.Fatal(page, err)
			}
			delivery, err := m.Delivery(ctx, page.Items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			var message notification.Message
			if err := json.Unmarshal(delivery.Payload, &message); err != nil {
				t.Fatal(err)
			}
			if message.NewRewardUSD == nil || *message.NewRewardUSD != tc.total || len(message.Sites) != 1 || len(message.Sites[0].Runs) != 1 {
				t.Fatal("notification lost USD reward", message)
			}
			view := message.Sites[0].Runs[0]
			if view.RewardSource != quotaUSD || view.RewardValue == nil || *view.RewardValue != tc.usd {
				t.Fatal(view)
			}

			// A fresh client cannot hide an accidental reprice behind its rate cache.
			changed.Store(true)
			f.Client = newapi.New(nil, f.UserAgent)
			history, err := f.History(ctx, "", "", "", r.ID)
			if err != nil || len(history) != 1 || history[0].RewardSource != quotaUSD || history[0].RewardValue == nil || *history[0].RewardValue != tc.usd {
				t.Fatal("history repriced a saved reward", history, err)
			}
			replay, err := f.Execute(ctx, "", a.ID, false)
			if err != nil || replay.NewlySigned != 0 || replay.NewQuota != 0 || replay.NewRewardUSD == nil || *replay.NewRewardUSD != "0" || posts.Load() != 1 || probes.Load() != tc.probes {
				t.Fatal("repeated submission, pricing, or reward counting", replay, posts.Load(), probes.Load(), err)
			}
		})
	}
}

func TestAnyRouterReceiptRewardSurvivesRestart(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		t.Run(fmt.Sprintf("rotate=%t", rotate), func(t *testing.T) {
			var posts, reads, probes atomic.Int32
			f := routerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix/api/status":
					probes.Add(1)
					fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":1000000}}`)
				case "/prefix/api/user/self":
					fmt.Fprint(w, `{"success":true,"data":{"id":71}}`)
				case "/prefix/api/user/checkin":
					if r.Method == "POST" {
						posts.Add(1)
						receipt(w, today, 42)
						return
					}
					switch reads.Add(1) {
					case 1:
						status(w, false)
					case 2:
						w.WriteHeader(503)
					default:
						status(w, true, map[string]any{"checkin_date": today})
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			})
			a := f.tokenAccount(t)
			pending := runOne(t, f.Runner, a)
			if pending.State != "verifying" || !pending.accepted || pending.receiptQuota == nil || *pending.receiptQuota != 42 || pending.Reward != nil || pending.RewardValue != nil || probes.Load() != 0 {
				t.Fatal("receipt reward exposed before verification", pending)
			}
			var value, source *string
			if err := f.DB.QueryRow("SELECT reward_value,reward_source FROM runs WHERE id=?", pending.ID).Scan(&value, &source); err != nil || value != nil || source != nil {
				t.Fatal("raw receipt persisted as a currency value", value, source, err)
			}
			if err := f.DB.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(t.Context(), f.dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer db.DB.Close()
			db.Now = f.Now
			config := service.Config{Store: db}
			restarted := Runner{Config: config, Client: newapi.New(nil, config.UserAgent)}
			f.clock.Add(61)
			if rotate {
				if err := restarted.SetCredentials(t.Context(), a.ID, service.AccountTokens{AccessToken: new("replacement-token")}); err != nil {
					t.Fatal(err)
				}
			}
			run := runOne(t, restarted, a)
			if rotate {
				run, err = restarted.Verify(t.Context(), pending.ID)
				if err != nil || run.State != "confirmed" || run.NewlySigned || run.Reward != nil || run.RewardValue != nil || probes.Load() != 0 {
					t.Fatal("stale receipt used after token replacement", run, probes.Load(), err)
				}
			} else if run.State != "signed" || !run.NewlySigned || run.Reward == nil || *run.Reward != 42 || run.RewardSource != quotaUSD || run.RewardValue == nil || *run.RewardValue != "0.000042" || probes.Load() != 1 {
				t.Fatal("receipt reward was lost or not converted after recovery", run, probes.Load())
			}
			if posts.Load() != 1 || reads.Load() != 3 {
				t.Fatal("recovery did not use only the status query", posts.Load(), reads.Load())
			}
		})
	}
}
