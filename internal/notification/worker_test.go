package notification

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"signplex/internal/service"
	"signplex/internal/store"
)

func TestWorkerWakeRetryAndPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.Now = time.Now
		f.NotificationWake = make(service.Wakeup, 1)
		var retryCalls atomic.Int32
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			status := http.StatusNoContent
			if r.URL.Host == "retry.invalid" && retryCalls.Add(1) == 1 {
				status = http.StatusBadRequest
			}
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: http.NoBody}, nil
		})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()

		channel := f.channel(t, "https://local.invalid")
		id, err := f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" || d.Attempts != 1 {
			t.Fatal("test notification did not wake the worker", d, err)
		}

		channel = f.channel(t, "https://retry.invalid")
		id, err = f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "failed" {
			t.Fatal(d, err)
		}
		time.Sleep(2 * time.Second)
		if err := f.Retry(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" || d.Attempts != 2 {
			t.Fatal("manual retry did not wake the worker", d, err)
		}

		peer, err := store.Open(t.Context(), f.dir, "", false)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		peer.Now = f.Now
		other := Manager{Config: service.Config{Store: peer}}
		channel = f.channel(t, "https://peer.invalid")
		id, err = other.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(30*time.Second - time.Nanosecond)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "pending" {
			t.Fatal("idle worker polled before the fallback interval", d, err)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" {
			t.Fatal("polling missed work from another process", d, err)
		}
		cancel()
		synctest.Wait()
	})
}

func TestWorkerRecoversExpiredSendOnStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.Now = time.Now
		channel := f.channel(t, "https://receiver.invalid")
		id, err := f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Idempotency-Key") != id {
				t.Error("recovery changed the event ID")
			}
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		})}
		if d, err := worker.claim(t.Context()); err != nil || d.id != id {
			t.Fatal(d, err)
		}
		time.Sleep(31 * time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		d, err := f.Delivery(t.Context(), id)
		if err != nil || d.State != "retry_wait" || len(d.History) != 1 || d.History[0].Error != "response_unknown" {
			t.Fatal("startup did not recover the expired lease", d, err)
		}
		time.Sleep(time.Until(time.Unix(d.NextAttempt, 0)))
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" || d.Attempts != 2 {
			t.Fatal("scheduled retry was lost", d, err)
		}
		cancel()
		synctest.Wait()
	})
}

func TestWorkerDispatchesBurstAtChannelDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.Now = time.Now
		f.NotificationWake = make(service.Wakeup, 1)
		channel := f.channel(t, "https://receiver.invalid")
		start := time.Now()
		var sends []time.Duration
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			sends = append(sends, time.Since(start))
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		time.Sleep(time.Second)
		for range 4 {
			if _, err := f.TestChannel(t.Context(), channel.ID); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		// The existing Webhook limiter rounds up to the next Unix second.
		want := []time.Duration{time.Second, 3 * time.Second, 5 * time.Second, 7 * time.Second}
		if !slices.Equal(sends, want) {
			t.Fatalf("send times %v, want %v", sends, want)
		}
	})
}

func TestWorkerWakesAtRetryTimeAfterFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.Now = time.Now
		channel := f.channel(t, "https://receiver.invalid")
		id, err := f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		var attempts atomic.Int32
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			status := http.StatusNoContent
			if attempts.Add(1) == 1 {
				status = http.StatusServiceUnavailable
			}
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: http.NoBody}, nil
		})}
		time.Sleep(250 * time.Millisecond)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		d, err := f.Delivery(t.Context(), id)
		if err != nil || d.State != "retry_wait" {
			t.Fatal(d, err)
		}
		time.Sleep(time.Until(time.Unix(d.NextAttempt, 0)) - time.Nanosecond)
		synctest.Wait()
		if attempts.Load() != 1 {
			t.Fatal("retried early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" || d.Attempts != 2 {
			t.Fatal("missed scheduled retry", d, err)
		}
	})
}

func TestWorkerWakesAtLeaseAndBatchDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.Now = time.Now
		channel := f.channel(t, "https://receiver.invalid")
		id, err := f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		})}
		// Simulate a peer that disappeared after claiming a delivery.
		if d, err := worker.claim(t.Context()); err != nil || d.id != id {
			t.Fatal(d, err)
		}
		time.Sleep(26 * time.Second)
		batch := f.batch(t, f.run(t, f.site))
		f.exec(t, "UPDATE notification_batches SET deadline_at=? WHERE id=?", f.Now().Unix()+7, batch)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "retry_wait" || d.Error != "response_unknown" {
			t.Fatal("missed lease expiry", d, err)
		}
		time.Sleep(3*time.Second - time.Nanosecond)
		synctest.Wait()
		if len(f.deliveries(t)) != 1 {
			t.Fatal("closed a pending batch early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		for _, d := range f.deliveries(t) {
			if d.Kind == "batch.summary" && d.State == "sent" && d.BatchID != nil && *d.BatchID == batch {
				return
			}
		}
		t.Fatal("missed batch deadline")
	})
}

func TestNextDelayRespectsAllDeliveryGates(t *testing.T) {
	f := setup(t)
	channel := f.channel(t, "https://receiver.invalid")
	worker := Worker{Manager: f.Manager}
	id, err := f.TestChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := f.Now()
	check := func(canSend bool, want time.Duration) {
		t.Helper()
		got, err := worker.nextDelay(t.Context(), now.Add(30*time.Second), canSend)
		if err != nil || got != want {
			t.Fatalf("next delay %v, want %v: %v", got, want, err)
		}
	}
	check(false, 30*time.Second)
	check(true, 0)
	f.exec(t, "UPDATE notification_deliveries SET next_attempt_at=? WHERE id=?", now.Unix()+4, id)
	f.exec(t, "UPDATE notification_rate_limits SET next_at=?,cooldown_until=?", now.Unix()+7, now.Unix()+13)
	check(true, 13*time.Second)
	f.exec(t, "UPDATE notification_rate_limits SET cooldown_until=0")
	check(true, 7*time.Second)
	f.exec(t, "UPDATE notification_deliveries SET next_attempt_at=? WHERE id=?", now.Unix()+12, id)
	check(true, 12*time.Second)
	// The recovery is due sooner but cannot be sent before the alert.
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,depends_on,payload,next_attempt_at,created_at)
		SELECT 'recovery',channel_id,routing_epoch,'recovery','run.recovered',id,payload,0,0 FROM notification_deliveries WHERE id=?`, id)
	check(true, 12*time.Second)
	f.exec(t, "UPDATE notification_channels SET revision=revision+1 WHERE id=?", channel.ID)
	check(true, 30*time.Second)
}

func TestWorkerDrainsReadyBatchesWithoutWaitingForPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		// More than a page of completed batches, all before their deadlines.
		f.exec(t, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<101)
			INSERT INTO notification_batches(id,trigger,created_at,first_pass_at,deadline_at)
			SELECT 'batch-'||i,'scheduled',1,2,? FROM seq`, f.Now().Unix()+900)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		worker := Worker{Manager: f.Manager}
		go worker.Run(ctx)
		synctest.Wait()
		var closed int
		if err := f.DB.QueryRow("SELECT count(*) FROM notification_batches WHERE closed_at IS NOT NULL").Scan(&closed); err != nil || closed != 101 {
			t.Fatal("ready batches left behind", closed, err)
		}
	})
}

func TestWorkerConcurrencyAndShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.NotificationWake = make(service.Wakeup, 1)
		for i := range 6 {
			channel := f.channel(t, fmt.Sprintf("https://receiver%d.invalid", i))
			if _, err := f.TestChannel(t.Context(), channel.ID); err != nil {
				t.Fatal(err)
			}
		}
		var started atomic.Int32
		release := make(chan struct{})
		worker := Worker{Manager: f.Manager, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			started.Add(1)
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-release:
				return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
			}
		})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopped := make(chan struct{})
		go func() {
			worker.Run(ctx)
			close(stopped)
		}()
		synctest.Wait()
		if n := started.Load(); n != 4 {
			t.Fatalf("started %d sends, want four concurrent sends", n)
		}
		release <- struct{}{}
		synctest.Wait()
		if n := started.Load(); n != 5 {
			t.Fatalf("started %d sends, want immediate dispatch after completion", n)
		}
		cancel()
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("worker did not finish active sends on shutdown")
		}
		counts := map[string]int{}
		for _, d := range f.deliveries(t) {
			counts[d.State]++
		}
		if counts["sent"] != 1 || counts["retry_wait"] != 4 || counts["pending"] != 1 {
			t.Fatal("shutdown lost delivery state", counts)
		}
	})
}

func TestWorkerPrunesHourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		channel := f.channel(t, "https://receiver.invalid")
		id, err := f.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		worker := Worker{Manager: f.Manager}
		d, err := worker.claim(t.Context())
		if err != nil || d.id != id {
			t.Fatal(d, err)
		}
		if err := worker.finish(t.Context(), d, Outcome{HTTP: http.StatusNoContent}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		f.clock.Add(31 * 24 * 3600)
		time.Sleep(time.Hour - time.Nanosecond)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.Payload == nil || len(d.History) != 1 {
			t.Fatal("queue polling pruned history before hourly maintenance", d, err)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.Payload != nil || len(d.History) != 0 {
			t.Fatal("hourly maintenance did not prune expired history", d, err)
		}
		cancel()
		synctest.Wait()
	})
}
