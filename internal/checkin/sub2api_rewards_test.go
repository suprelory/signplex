package checkin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/sub2api"
)

func TestSub2APIRewardsReachHistoryAndNotifications(t *testing.T) {
	for _, tc := range []struct {
		name, receipt, status string
		want, total           *string
		raw, already, legacy  bool
	}{
		{name: "receipt wins", receipt: "25.000000", status: "99", want: new("25"), total: new("25")},
		{name: "status fallback", receipt: "null", status: `"0.125000"`, want: new("0.125"), total: new("0.125")},
		{name: "zero receipt", receipt: "0", status: "99", want: new("0"), total: new("0")},
		{name: "scientific notation", receipt: "1.25e-7", status: "null", want: new("0.000000125"), total: new("0.000000125")},
		{name: "large exact decimal", receipt: `"9007199254740993.010000"`, status: "null", want: new("9007199254740993.01"), total: new("9007199254740993.01")},
		{name: "missing reward", receipt: "null", status: "null"},
		{name: "already signed", receipt: "null", status: "3.5", want: new("3.5"), total: new("0"), already: true},
		{name: "legacy source", receipt: "2.5e1", status: "99", want: new("25"), total: new("25"), legacy: true},
		{name: "text stays local", receipt: `"2 积分"`, status: "null", want: new("2 积分"), total: new("0"), raw: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			f := forkFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /prefix/ext/state":
					fmt.Fprintf(w, `{"code":0,"data":{"checked":%t,"bonus":%s}}`, tc.already || posts.Load() > 0, tc.status)
				case "POST /prefix/ext/claim":
					posts.Add(1)
					fmt.Fprintf(w, `{"code":0,"data":{"credits":%s}}`, tc.receipt)
				case "GET /prefix/api/v1/auth/me":
					fmt.Fprint(w, `{"code":0,"data":{"id":1,"balance":10}}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}, sub2api.Config{StatusPath: "/ext/state", SubmitPath: "/ext/claim", StatusRule: sub2api.StatusRule{Field: "data.checked"}, RewardField: "data.credits", StatusRewardField: "data.bonus"})
			a := f.panelAccount(t, "work", service.AccountTokens{AuthToken: "first"})
			m := notificationManager(t, f)
			ctx := t.Context()
			batch, err := f.Execute(ctx, "", a.ID, false)
			if err != nil || len(batch.Accounts) != 1 {
				t.Fatal(batch, err)
			}
			state, newly := "signed", 1
			if tc.already {
				state, newly = "already_signed", 0
			}
			source := "sub2api_usd"
			if tc.raw {
				source = "sub2api_raw"
			}
			checkAmount := func(label string, got, want *string) {
				t.Helper()
				if got == nil || want == nil {
					if got != want {
						t.Fatalf("%s: missing amount = %t, want %t", label, got == nil, want == nil)
					}
					return
				}
				if *got != *want {
					t.Fatalf("%s: got %q, want %q", label, *got, *want)
				}
			}
			run := batch.Accounts[0]
			if run.State != state || run.RewardSource != source || batch.Completed != 1 || batch.NewlySigned != newly || posts.Load() != int32(newly) {
				t.Fatalf("batch %+v, posts %d", batch, posts.Load())
			}
			checkAmount("execution reward", run.RewardValue, tc.want)
			checkAmount("execution total", batch.NewRewardUSD, tc.total)
			checkAmount("site total", batch.Sites[f.site.ID].NewRewardUSD, tc.total)
			var saved *string
			var savedSource string
			if err = f.DB.QueryRowContext(ctx, `SELECT reward_value,COALESCE(reward_source,'') FROM runs WHERE id=?`, run.ID).Scan(&saved, &savedSource); err != nil || savedSource != source {
				t.Fatal("saved source", savedSource, err)
			}
			checkAmount("saved reward", saved, tc.want)
			if tc.legacy {
				// Old versions stored the raw decimal without a unit/source marker.
				if _, err = f.DB.ExecContext(ctx, `UPDATE runs SET reward_value=?,reward_source=NULL WHERE id=?`, tc.receipt, run.ID); err != nil {
					t.Fatal(err)
				}
			}
			history, err := f.History(ctx, "", "", "", run.ID)
			if err != nil || len(history) != 1 || history[0].RewardSource != source {
				t.Fatal(history, err)
			}
			checkAmount("history reward", history[0].RewardValue, tc.want)
			if err = m.Materialize(ctx); err != nil {
				t.Fatal(err)
			}
			page, err := m.Deliveries(ctx, notification.DeliveryFilter{Limit: 10})
			if err != nil || len(page.Items) != 1 || page.Items[0].Kind != "batch.summary" {
				t.Fatal(page, err)
			}
			delivery, err := m.Delivery(ctx, page.Items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			var msg notification.Message
			if err = json.Unmarshal(delivery.Payload, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Counts == nil || msg.Counts.Total != 1 || msg.Counts.Signed != newly || len(msg.Sites) != 1 || len(msg.Sites[0].Runs) != 1 {
				t.Fatalf("notification %+v", msg)
			}
			checkAmount("notification total", msg.NewRewardUSD, tc.total)
			checkAmount("notification site total", msg.Sites[0].NewRewardUSD, tc.total)
			view := msg.Sites[0].Runs[0]
			if view.State != state || view.RewardSource != source {
				t.Fatalf("notification run %+v", view)
			}
			wantNotice := tc.want
			if tc.raw {
				wantNotice = nil
			}
			checkAmount("notification reward", view.RewardValue, wantNotice)
			replay, err := f.Execute(ctx, "", a.ID, false)
			if err != nil || replay.NewlySigned != 0 || posts.Load() != int32(newly) {
				t.Fatal("repeat execution", replay, err)
			}
			checkAmount("repeat total", replay.NewRewardUSD, new("0"))
			if err = m.Materialize(ctx); err != nil {
				t.Fatal(err)
			}
			page, err = m.Deliveries(ctx, notification.DeliveryFilter{Limit: 10})
			if err != nil || len(page.Items) != 1 {
				t.Fatal("repeat notification", page, err)
			}
			if tc.legacy {
				if err = f.DB.QueryRowContext(ctx, `SELECT reward_value,COALESCE(reward_source,'') FROM runs WHERE id=?`, run.ID).Scan(&saved, &savedSource); err != nil || savedSource != "" || saved == nil || *saved != tc.receipt {
					t.Fatal("reading legacy history rewrote its reward", savedSource, saved, err)
				}
			}
		})
	}
}
