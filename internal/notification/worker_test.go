package notification

import (
	"context"
	"fmt"
	"net/http"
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
		f.clock.Add(2)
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
		defer peer.DB.Close()
		peer.Now = f.Now
		other := Manager{Config: service.Config{Store: peer}}
		channel = f.channel(t, "https://peer.invalid")
		id, err = other.TestChannel(t.Context(), channel.ID)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "pending" {
			t.Fatal(d, err)
		}
		time.Sleep(5 * time.Second)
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
		f.clock.Add(31)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go worker.Run(ctx)
		synctest.Wait()
		d, err := f.Delivery(t.Context(), id)
		if err != nil || d.State != "retry_wait" || len(d.History) != 1 || d.History[0].Error != "response_unknown" {
			t.Fatal("startup did not recover the expired lease", d, err)
		}
		f.clock.Store(d.NextAttempt)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if d, err := f.Delivery(t.Context(), id); err != nil || d.State != "sent" || d.Attempts != 2 {
			t.Fatal("scheduled retry was lost", d, err)
		}
		cancel()
		synctest.Wait()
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
