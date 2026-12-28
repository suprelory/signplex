package notification

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"signplex/internal/service"
)

func TestDeleteDeliveryPreservesNotificationDependencies(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	channel := f.channel(t, "https://receiver.invalid")
	f.exec(t, "INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,attempts,next_attempt_at,created_at,sent_at) VALUES('alert',?,1,'alert/1','run.alert','message','sent',1,0,0,1)", channel.ID)
	f.exec(t, "INSERT INTO notification_delivery_attempts(delivery_id,attempt_no,started_at,finished_at) VALUES('alert',1,0,1)")
	f.exec(t, "INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,depends_on,payload,next_attempt_at,created_at) VALUES('recovery',?,1,'recovered/1','run.recovered','alert','recovery',0,0)", channel.ID)

	if err := f.DeleteDelivery(ctx, "alert"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Delivery(ctx, "alert"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted history is still accessible: %v", err)
	}
	var payloadRemoved, dependencyIntact bool
	var attempts int
	err := f.DB.QueryRowContext(ctx, "SELECT payload IS NULL, EXISTS(SELECT 1 FROM notification_deliveries WHERE id='recovery' AND state='pending' AND depends_on=d.id), (SELECT COUNT(*) FROM notification_delivery_attempts WHERE delivery_id=d.id) FROM notification_deliveries d WHERE d.id='alert' AND d.event_key='alert/1' AND d.state='sent'").Scan(&payloadRemoved, &dependencyIntact, &attempts)
	if err != nil || !payloadRemoved || !dependencyIntact || attempts != 0 {
		t.Fatalf("payload removed: %v, dependency intact: %v, attempts: %d, error: %v", payloadRemoved, dependencyIntact, attempts, err)
	}
}

func TestDeleteDeliveryRemovesItFromChannelSummaries(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	channel := f.channel(t, "https://receiver.invalid")
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,next_attempt_at,created_at,finished_at,sent_at)
		VALUES('old-success',?,1,'old-success','batch.summary',NULL,'sent',0,10,10,10)`, channel.ID)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,next_attempt_at,last_error_code,created_at,finished_at)
		VALUES('old-failure',?,1,'old-failure','batch.summary',NULL,'failed',0,'network',20,20)`, channel.ID)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,next_attempt_at,created_at,finished_at,sent_at)
		VALUES('new-success',?,1,'new-success','batch.summary',NULL,'sent',0,30,30,30)`, channel.ID)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,next_attempt_at,last_error_code,created_at,finished_at)
		VALUES('new-failure',?,1,'new-failure','batch.summary',NULL,'failed',0,'timeout',40,40)`, channel.ID)

	if err := f.DeleteDeliveries(ctx, []string{"new-success", "new-failure"}); err != nil {
		t.Fatal(err)
	}
	channels, err := f.Channels(ctx)
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels = %+v, err = %v", channels, err)
	}
	if channels[0].LastSuccess == nil || *channels[0].LastSuccess != 10 || channels[0].LastError != "network" {
		t.Fatalf("deleted deliveries remain in channel summary: success=%v error=%q", channels[0].LastSuccess, channels[0].LastError)
	}
}

func TestDeliveryPagesBreakTiesAndSkipDeletedRows(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	channel := f.channel(t, "https://receiver.invalid")
	for _, id := range []string{"d", "b", "e", "a", "c"} {
		f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,state,next_attempt_at,created_at,finished_at)
			VALUES(?,?,1,?,'batch.summary','failed',0,10,10)`, id, channel.ID, id)
	}
	if err := f.DeleteDelivery(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	for _, channelID := range []string{"", channel.ID} {
		for i, want := range [][2]string{{"e", "d"}, {"b", "a"}} {
			page, err := f.Deliveries(ctx, DeliveryFilter{ChannelID: channelID, Limit: 2, Offset: 2 * i})
			if err != nil || page.Total != 4 || page.HasMore != (i == 0) || len(page.Items) != 2 ||
				page.Items[0].ID != want[0] || page.Items[1].ID != want[1] {
				t.Fatalf("channel %q page %d: %+v, err=%v", channelID, i, page, err)
			}
		}
	}
}

func TestDeleteDeliveriesIsAtomic(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	channel := f.channel(t, "https://receiver.invalid")
	for _, state := range []string{"sent", "failed", "canceled", "pending", "sending", "retry_wait"} {
		f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,attempts,next_attempt_at,created_at,finished_at)
			VALUES(?,?,1,?,'batch.summary',?,?,1,0,0,1)`, state, channel.ID, state, []byte("{}"), state)
		f.exec(t, "INSERT INTO notification_delivery_attempts(delivery_id,attempt_no,started_at) VALUES(?,1,0)", state)
	}
	for _, state := range []string{"pending", "sending", "retry_wait"} {
		if err := f.DeleteDeliveries(ctx, []string{"sent", state}); !errors.Is(err, ErrDeliveryActive) {
			t.Fatalf("mixed selection with %s: %v", state, err)
		}
	}
	if err := f.DeleteDeliveries(ctx, []string{"sent", "missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		page, err := f.Deliveries(ctx, DeliveryFilter{ChannelID: channel.ID, Limit: 10})
		if err != nil || page.Total != want || len(page.Items) != want {
			t.Fatalf("history: %+v, %v", page, err)
		}
		var bodies, attempts int
		err = f.DB.QueryRow(`SELECT COUNT(payload), (SELECT COUNT(*) FROM notification_delivery_attempts) FROM notification_deliveries`).Scan(&bodies, &attempts)
		if err != nil || bodies != want || attempts != want {
			t.Fatalf("bodies=%d attempts=%d want=%d: %v", bodies, attempts, want, err)
		}
	}
	check(6)
	if err := f.DeleteDeliveries(ctx, []string{"sent", "failed", "canceled"}); err != nil {
		t.Fatal(err)
	}
	check(3)
	for _, id := range []string{"sent", "failed", "canceled"} {
		if err := f.Retry(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("retry %s: %v", id, err)
		}
	}
}

func TestDeleteDeliveriesPageLimit(t *testing.T) {
	f := setup(t)
	channel := f.channel(t, "https://receiver.invalid")
	ids := make([]string, maxDeliveryPageSize)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
		f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,state,next_attempt_at,created_at)
			VALUES(?,?,1,?,'batch.summary','sent',0,0)`, ids[i], channel.ID, ids[i])
	}
	var invalid service.InvalidInput
	if err := f.DeleteDeliveries(t.Context(), append(ids, "extra")); !errors.As(err, &invalid) {
		t.Fatalf("oversized selection: %v", err)
	}
	if err := f.DeleteDeliveries(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
}
