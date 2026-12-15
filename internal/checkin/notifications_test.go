package checkin

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/store"
)

func notificationManager(t *testing.T, f *fixture) notification.Manager {
	t.Helper()
	m := notification.Manager{Config: f.Config}
	_, err := m.SaveChannel(t.Context(), "", notification.ChannelInput{Kind: new("webhook"), Name: new("签到通知"), Enabled: new(true), Destination: &notification.DestinationEdit{URL: new("https://receiver.invalid")}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}
func TestNotificationBatchesFromManualAndScheduledExecution(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			flags(w, true, false)
		case "/prefix/api/user/checkin":
			status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 10})
		default:
			http.NotFound(w, r)
		}
	})
	a, b := f.account(t, "one", "one"), f.account(t, "two", "two")
	f.NotificationWake = make(service.Wakeup, 1)
	m := notificationManager(t, f)
	batch, err := f.Execute(t.Context(), f.site.ID, "", false)
	if err != nil || len(batch.Accounts) != 2 {
		t.Fatal(batch, err)
	}
	select {
	case <-f.NotificationWake:
	default:
		t.Fatal("completed check-in batch did not wake notifications")
	}
	if err = m.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	p, err := m.Deliveries(t.Context(), notification.DeliveryFilter{Limit: 10})
	if err != nil || len(p.Items) != 1 || p.Items[0].Kind != "batch.summary" {
		t.Fatal(p, err)
	}
	d, err := m.Delivery(t.Context(), p.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var msg notification.Message
	json.Unmarshal(d.Payload, &msg)
	if msg.Counts.Total != 2 || msg.Counts.AlreadySigned != 2 {
		t.Fatal(msg)
	}
	runOne(t, f.Runner, a)
	runOne(t, f.Runner, b)
	if _, err = f.Verify(t.Context(), batch.Accounts[0].ID); err != nil {
		t.Fatal(err)
	}
	if err = m.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = f.DB.QueryRow("SELECT COUNT(*) FROM notification_batches").Scan(&count); err != nil || count != 1 {
		t.Fatal("repeat click created batch", count, err)
	}

	s2, err := f.CreateSite(t.Context(), service.Site{Name: "west", BaseURL: f.site.BaseURL + "/west", Timezone: "America/New_York", Cron: "0 8 * * *"}, true)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.CreateAccount(t.Context(), s2.ID, "west-account", "", 0, "", service.AccountTokens{Token: "west-token"})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Store(time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC).Unix())
	if _, err = f.DB.Exec("UPDATE accounts SET next_due_at=?,next_scheduled_at=? WHERE id IN (?,?)", f.Now().Unix(), f.Now().Unix(), a.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	items, err := f.due(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	batchID := ""
	for _, i := range items {
		if i.batch != "" {
			if batchID != "" {
				t.Fatal("split scheduled batch")
			}
			batchID = i.batch
		}
	}
	if batchID == "" {
		t.Fatal("missing scheduled batch")
	}
	if err = f.DB.QueryRow("SELECT COUNT(DISTINCT site_id) FROM notification_batch_members WHERE batch_id=?", batchID).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	f.Close()
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Now = f.Now
	f.Store = db
	items, err = f.due(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		if i.batch != "" {
			t.Fatal("restart retry created a new batch")
		}
	}
	if err = f.DB.QueryRow("SELECT COUNT(*) FROM notification_batches").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestNotificationSubscriptionDoesNotIncludeExistingRuns(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/status":
			flags(w, true, false)
		case "/prefix/api/user/checkin":
			status(w, true, map[string]any{"checkin_date": today})
		default:
			http.NotFound(w, r)
		}
	})
	a := f.account(t, "old", "old-token")
	runOne(t, f.Runner, a)
	m := notificationManager(t, f)
	runOne(t, f.Runner, a)
	b := f.account(t, "new", "new-token")
	runOne(t, f.Runner, b)
	if err := m.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := f.DB.QueryRow("SELECT COUNT(*) FROM notification_batch_members").Scan(&count); err != nil || count != 1 {
		t.Fatal("subscribed old run", count, err)
	}
}
