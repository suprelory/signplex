package checkin

import (
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"testing"

	"signplex/internal/service"
	"signplex/internal/store"
)

func TestDeleteWhileCheckingAndRunIDsAfterRestart(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		close(entered)
		<-release
		status(w, true, map[string]any{"checkin_date": today, "quota_awarded": 0})
	})
	t.Cleanup(unblock)
	a := f.account(t, "first", "token-first")
	type result struct {
		batch Batch
		err   error
	}
	done := make(chan result, 1)
	go func() {
		batch, err := f.Execute(t.Context(), "", a.ID, false)
		done <- result{batch, err}
	}()
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	for _, err := range []error{f.DeleteAccount(t.Context(), f.site.ID, a.ID), f.DeleteSite(t.Context(), f.site.ID)} {
		if !errors.Is(err, service.ErrDeletionBusy) {
			t.Fatal("deletion must refuse a live checkin", err)
		}
	}
	unblock()
	out := <-done
	if out.err != nil || len(out.batch.Accounts) != 1 || out.batch.Accounts[0].State != "already_signed" {
		t.Fatal(out)
	}
	oldID := out.batch.Accounts[0].ID
	if err := f.DeleteAccount(t.Context(), f.site.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.DB.Close() })
	f.Store = reopened
	b := f.account(t, "second", "token-second")
	items, err := f.manual(t.Context(), "", b.ID)
	if err != nil || len(items) != 1 || items[0].id <= oldID {
		t.Fatalf("deleted run ID was reused after restart: old=%d, new=%v, err=%v", oldID, items, err)
	}
	if _, err := f.Verify(t.Context(), oldID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale run ID must not address the new account", err)
	}
	if _, err := f.Execute(t.Context(), "", a.ID, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted account was scheduled", err)
	}
}
