package checkin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// blockedSubmit is a New API site that holds the first submission so a test
// can observe the batch while it is in flight.
func blockedSubmit(t *testing.T, entered chan<- struct{}, release <-chan struct{}) (http.HandlerFunc, *atomic.Int32) {
	t.Helper()
	posts := new(atomic.Int32)
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			flags(w, true, false)
		case r.URL.Path == "/prefix/api/user/checkin" && r.Method == http.MethodGet:
			if posts.Load() == 0 {
				status(w, false)
			} else {
				status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 9})
			}
		case r.URL.Path == "/prefix/api/user/checkin":
			if posts.Add(1) == 1 {
				close(entered)
			}
			select {
			case <-release:
				receipt(w, today, 9)
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}, posts
}

func waitBatch(t *testing.T, w Runner, id string, done func(BatchStatus) bool) BatchStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, err := w.BatchStatus(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if done(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch did not reach the expected state: %+v", status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestManualBatchOutlivesItsRequest(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	handler, posts := blockedSubmit(t, entered, release)
	f := setup(t, handler)
	f.Batches = NewBatches(t.Context())
	t.Cleanup(f.Batches.Wait)
	a := f.account(t, "work", "work")

	request, cancel := context.WithCancel(t.Context())
	started, err := f.Start(request, "", a.ID)
	cancel()
	if err != nil || !started.Running || started.ID == "" || started.Total != 1 || started.Completed != 0 || !inFlight(started.Accounts[0].State) {
		t.Fatalf("start %+v %v", started, err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the batch stopped with its request")
	}
	// A live batch is still observable while another job owns the writer.
	tx, err := f.DB.BeginTx(t.Context(), nil)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	readCtx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	progress, err := f.BatchStatus(readCtx, started.ID)
	stop()
	tx.Rollback()
	close(release)
	if err != nil || !progress.Running || progress.Completed != 0 || len(progress.Accounts) != 1 ||
		progress.Accounts[0].State != "submitting" || progress.Accounts[0].ID != started.Accounts[0].ID {
		t.Fatalf("progress %+v, err=%v", progress, err)
	}
	final := waitBatch(t, f.Runner, started.ID, func(s BatchStatus) bool { return !s.Running })
	r := final.Accounts[0]
	if final.Error != "" || final.Completed != 1 || final.NewlySigned != 1 || final.NewQuota != 9 || r.State != "signed" || !r.NewlySigned || posts.Load() != 1 {
		t.Fatalf("final %+v", final)
	}
	if again, err := f.BatchStatus(t.Context(), started.ID); err != nil || again.NewlySigned != 1 {
		t.Fatalf("a finished batch must keep its result: %+v %v", again, err)
	}
	if _, err = f.BatchStatus(t.Context(), "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown batch: %v", err)
	}
}

func TestManualBatchShowsQueuedRetriesAsPending(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	handler, _ := blockedSubmit(t, entered, release)
	f := setup(t, handler)
	f.Batches = NewBatches(t.Context())
	t.Cleanup(f.Batches.Wait)
	first := f.account(t, "first", "work")
	second := f.account(t, "second", "replacement")
	// The second account failed earlier today; the site batch will retry it after the first.
	if _, err := f.DB.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,reason,created_at,updated_at)
		VALUES(?,?,'UTC','manual','failed','auth_invalid',?,?)`, second.ID, today, f.Now().Unix(), f.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	started, err := f.Start(t.Context(), f.site.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	// Accounts are listed by run ID, so the earlier failure comes first.
	byAccount := func(s BatchStatus) map[string]Run {
		runs := map[string]Run{}
		for _, r := range s.Accounts {
			runs[r.AccountID] = r
		}
		return runs
	}
	progress := waitBatch(t, f.Runner, started.ID, func(s BatchStatus) bool {
		return byAccount(s)[first.ID].State == "submitting" || byAccount(s)[second.ID].State == "submitting"
	})
	runs := byAccount(progress)
	if len(runs) != 2 || !progress.Running || progress.Completed != 0 {
		t.Fatalf("progress %+v", progress)
	}
	for _, r := range runs {
		if r.State != "submitting" && (r.State != "pending" || r.Reason != "") {
			t.Fatalf("a queued retry must not show its earlier failure: %+v", r)
		}
	}
	close(release)
	final := waitBatch(t, f.Runner, started.ID, func(s BatchStatus) bool { return !s.Running })
	if final.Completed != 2 || byAccount(final)[second.ID].Reason == "auth_invalid" {
		t.Fatalf("final %+v", final)
	}
}

func TestManualBatchStopsWithTheServer(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	handler, _ := blockedSubmit(t, entered, release)
	f := setup(t, handler)
	lifetime, stop := context.WithCancel(t.Context())
	f.Batches = NewBatches(lifetime)
	a := f.account(t, "work", "work")
	started, err := f.Start(t.Context(), "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	stop()
	stopped := make(chan struct{})
	go func() { f.Batches.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown did not stop the batch")
	}
	if status, err := f.BatchStatus(t.Context(), started.ID); err != nil || status.Running {
		t.Fatalf("stopped batch %+v %v", status, err)
	}
}

func TestManualBatchRejectsPausedTargetsBeforeStarting(t *testing.T) {
	f := setup(t, http.NotFound)
	f.Batches = NewBatches(t.Context())
	a := f.account(t, "work", "work")
	if _, err := f.DB.Exec("UPDATE accounts SET enabled=0 WHERE id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Start(t.Context(), "", a.ID); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("paused account: %v", err)
	}
	empty, err := f.Start(t.Context(), f.site.ID, "")
	if err != nil || empty.Running || empty.Total != 0 || empty.Accounts == nil {
		t.Fatalf("site without enabled accounts: %+v %v", empty, err)
	}
	if _, err = f.DB.Exec("UPDATE sites SET enabled=0 WHERE id=?", f.site.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Start(t.Context(), f.site.ID, ""); !errors.Is(err, ErrSiteDisabled) {
		t.Fatalf("paused site: %v", err)
	}
	if _, err = f.Start(t.Context(), f.site.ID, a.ID); err == nil {
		t.Fatal("a batch needs exactly one scope")
	}
}

func TestBatchRegistryKeepsRunningAndRecentResults(t *testing.T) {
	b := NewBatches(t.Context())
	now := time.Unix(1_800_000_000, 0)
	b.add("running", &batchJob{running: true, finished: now.Add(-time.Hour)}, now)
	b.add("expired", &batchJob{finished: now.Add(-batchRetention - time.Second)}, now)
	for i := range maxBatches {
		b.add(fmt.Sprint("recent-", i), &batchJob{finished: now.Add(time.Duration(i) * time.Second)}, now)
	}
	if len(b.jobs) != maxBatches || b.jobs["running"] == nil || b.jobs["expired"] != nil || b.jobs["recent-0"] != nil || b.jobs["recent-1"] == nil {
		t.Fatalf("kept %d batches", len(b.jobs))
	}
	if b.lookup("recent-1", now.Add(batchRetention)) == nil || len(b.jobs) != maxBatches {
		t.Fatal("reading a batch must not evict another one")
	}
	if b.lookup("recent-2", now.Add(batchRetention+3*time.Second)) != nil || b.jobs["running"] == nil {
		t.Fatal("finished batches must expire after the retention period")
	}
}
