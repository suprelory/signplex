package historycleanup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/storetest"
)

func TestCleanupWakeAndPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		f.CleanupWake = make(service.Wakeup, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go f.Manager.Run(ctx)
		synctest.Wait()

		f.run(t, f.account, "2026-10-01", "UTC", "signed")
		manual := f.preview(t, Scope{OlderThanDays: 30})
		f.start(t, manual)
		synctest.Wait()
		if j := f.job(t, manual.ID); j.State != "succeeded" || j.Deleted != 1 {
			t.Fatal("manual cleanup did not wake the worker", j)
		}

		f.run(t, f.account, "2026-10-02", "UTC", "signed")
		settings, err := f.Settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.SaveSettings(t.Context(), SettingsInput{Enabled: new(true), RetentionDays: 30, Revision: settings.Revision}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.count(t, 0, "SELECT COUNT(*) FROM runs")

		peer, err := store.Open(t.Context(), f.dir, "", false)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		peer.Now = f.Now
		other := Manager{Config: service.Config{Store: peer}}
		f.run(t, f.account, "2026-10-03", "UTC", "signed")
		queued := f.preview(t, Scope{OlderThanDays: 30})
		if _, err := other.Start(t.Context(), queued.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(29 * time.Second)
		synctest.Wait()
		if j := f.job(t, queued.ID); j.State != "queued" {
			t.Fatal("cleanup polled before the fallback interval", j)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if j := f.job(t, queued.ID); j.State != "succeeded" || j.Deleted != 1 {
			t.Fatal("polling missed work from another process", j)
		}
		cancel()
		synctest.Wait()
	})
}

type fixture struct {
	Manager
	dir     string
	clock   *atomic.Int64
	site    service.Site
	account service.Account
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	s, err := storetest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	clock := new(atomic.Int64)
	clock.Store(time.Date(2026, 11, 29, 0, 30, 0, 0, time.UTC).Unix())
	s.Now = func() time.Time { return time.Unix(clock.Load(), 0) }
	f := &fixture{Manager: Manager{Config: service.Config{Store: s}}, dir: dir, clock: clock}
	f.site, err = f.AddSite(t.Context(), "test", "https://test.invalid", "UTC", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	f.account, err = f.CreateAccount(t.Context(), f.site.ID, "test", "", 0, "", service.AccountTokens{Token: "fixture-token"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) exec(t *testing.T, q string, args ...any) sql.Result {
	t.Helper()
	r, err := f.DB.ExecContext(t.Context(), q, args...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func (f *fixture) count(t *testing.T, want int, q string, args ...any) {
	t.Helper()
	var got int
	if err := f.DB.QueryRowContext(t.Context(), q, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d want %d: %v", q, got, want, err)
	}
}
func (f *fixture) run(t *testing.T, a service.Account, day, zone, state string) int64 {
	t.Helper()
	r := f.exec(t, `INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,?,?,'manual',?,1,2)`, a.ID, day, zone, state)
	id, err := r.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at) VALUES(?,'status',1,1,2)`, id)
	f.exec(t, `INSERT INTO verification_tasks(run_id,provider,platform_name,started_at,finished_at,result_code) VALUES(?,'pigeonw','PigeonW',1,2,'solved')`, id)
	return id
}
func (f *fixture) preview(t *testing.T, scope Scope) Job {
	t.Helper()
	j, err := f.Preview(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func (f *fixture) start(t *testing.T, j Job) {
	t.Helper()
	if _, err := f.Start(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) process(t *testing.T) {
	t.Helper()
	if err := f.Process(t.Context()); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) job(t *testing.T, id string) Job {
	t.Helper()
	j, err := f.Job(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func (f *fixture) foreignKeys(t *testing.T) {
	t.Helper()
	rows, err := f.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("invalid foreign keys", rows.Err())
	}
}

func TestCleanupDateBoundaryAndFrozenPreview(t *testing.T) {
	f := setup(t)
	old := f.run(t, f.account, "2026-10-29", "UTC", "signed")
	f.run(t, f.account, "2026-10-30", "UTC", "signed") // exact cutoff is retained
	f.run(t, f.account, "2026-11-29", "UTC", "signed")
	a, err := f.CreateAccount(t.Context(), f.site.ID, "hawaii", "", 0, "", service.AccountTokens{Token: "hawaii-token"})
	if err != nil {
		t.Fatal(err)
	}
	f.run(t, a, "2026-10-29", "Pacific/Honolulu", "signed") // local today is Nov 28
	f.exec(t, `INSERT INTO account_balances(account_id,credential_version,attempt_id,usd,rate_source,reason) VALUES(?,1,1,'1.25','site','')`, f.account.ID)
	j := f.preview(t, Scope{OlderThanDays: 30})
	if j.Eligible != 1 || j.Matched != 1 {
		t.Fatal(j)
	}
	f.run(t, f.account, "2026-10-28", "UTC", "signed") // added after preview: not authorized
	f.start(t, j)
	f.process(t)
	j = f.job(t, j.ID)
	if j.State != "succeeded" || j.Deleted != 1 || j.Skipped != 0 {
		t.Fatal(j)
	}
	f.count(t, 0, "SELECT COUNT(*) FROM runs WHERE id=?", old)
	f.count(t, 4, "SELECT COUNT(*) FROM runs")
	f.count(t, 4, "SELECT COUNT(*) FROM attempts")
	f.count(t, 4, "SELECT COUNT(*) FROM verification_tasks")
	f.count(t, 1, "SELECT COUNT(*) FROM account_balances WHERE usd='1.25'")
	f.count(t, 2, "SELECT COUNT(*) FROM accounts WHERE token_box IS NOT NULL AND next_due_at IS NOT NULL AND last_run_at IS NOT NULL")
	f.foreignKeys(t)
}

func TestCleanupScopeAndProtectedStates(t *testing.T) {
	f := setup(t)
	for i, state := range []string{"signed", "already_signed", "confirmed", "failed", "expired", "unknown", "needs_action", "pending", "checking", "submitting", "verifying"} {
		f.run(t, f.account, fmt.Sprintf("2026-10-%02d", i+1), "UTC", state)
	}
	running := f.run(t, f.account, "2026-10-20", "UTC", "failed")
	f.exec(t, "UPDATE runs SET lease_id='live',lease_until=? WHERE id=?", f.Now().Add(time.Minute).Unix(), running)
	retry := f.run(t, f.account, "2026-10-21", "UTC", "failed")
	f.exec(t, "UPDATE runs SET next_try_at=1 WHERE id=?", retry)
	f.run(t, f.account, "2026-11-29", "UTC", "needs_action")
	f.run(t, f.account, "2026-11-30", "UTC", "signed")
	other, err := f.CreateAccount(t.Context(), f.site.ID, "other", "", 0, "", service.AccountTokens{Token: "other-token"})
	if err != nil {
		t.Fatal(err)
	}
	f.run(t, other, "2026-10-01", "UTC", "signed")
	j := f.preview(t, Scope{SiteID: f.site.ID, AccountID: f.account.ID, BeforeDate: "2026-12-01"})
	if j.Eligible != 8 || j.SkipReasons["unfinished"] != 4 || j.SkipReasons["running"] != 1 || j.SkipReasons["current_day"] != 2 {
		t.Fatal(j)
	}
	f.start(t, j)
	f.process(t)
	if got := f.job(t, j.ID); got.Deleted != 8 || got.Skipped != 7 {
		t.Fatal(got)
	}
	f.count(t, 8, "SELECT COUNT(*) FROM runs")
	f.count(t, 0, "SELECT COUNT(*) FROM runs WHERE id=?", retry)
	f.count(t, 1, "SELECT COUNT(*) FROM runs WHERE account_id=?", other.ID)
	f.foreignKeys(t)
}

func TestAutomaticCleanupIncludesAbnormalRunsWithRetryTime(t *testing.T) {
	f := setup(t)
	for i, state := range []string{"failed", "needs_action", "unknown", "expired"} {
		f.run(t, f.account, fmt.Sprintf("2026-10-%02d", i+1), "UTC", state)
	}
	f.run(t, f.account, "2026-10-30", "UTC", "failed") // exact cutoff
	f.run(t, f.account, "2026-10-05", "UTC", "verifying")
	f.exec(t, "UPDATE runs SET next_try_at=?", f.Now().Add(time.Hour).Unix())
	s, err := f.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.SaveSettings(t.Context(), SettingsInput{Enabled: new(true), RetentionDays: 30, Revision: s.Revision}); err != nil {
		t.Fatal(err)
	}
	f.process(t)
	s, err = f.Settings(t.Context())
	if err != nil || s.Last == nil || s.Last.Trigger != "automatic" || s.Last.State != "succeeded" {
		t.Fatal(s, err)
	}
	if j := s.Last; j.Matched != 5 || j.Eligible != 4 || j.Deleted != 4 || j.Skipped != 1 || j.SkipReasons["unfinished"] != 1 {
		t.Fatal(j)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM runs WHERE target_day='2026-10-30'")
	f.count(t, 1, "SELECT COUNT(*) FROM runs WHERE state='verifying'")
	f.count(t, 2, "SELECT COUNT(*) FROM attempts")
	f.count(t, 2, "SELECT COUNT(*) FROM verification_tasks")
	f.foreignKeys(t)
}

func TestCleanupRechecksEligibilityAndDoesNotExpandPreview(t *testing.T) {
	f := setup(t)
	id := f.run(t, f.account, "2026-10-01", "UTC", "failed")
	f.exec(t, "UPDATE runs SET next_try_at=1 WHERE id=?", id)
	pending := f.run(t, f.account, "2026-10-02", "UTC", "pending")
	j := f.preview(t, Scope{OlderThanDays: 30})
	f.exec(t, "UPDATE runs SET lease_id='live',lease_until=? WHERE id=?", f.Now().Add(time.Minute).Unix(), id)
	f.exec(t, "UPDATE runs SET state='signed' WHERE id=?", pending)
	f.start(t, j)
	f.process(t)
	j = f.job(t, j.ID)
	if j.Deleted != 0 || j.Skipped != 2 || j.SkipReasons["running"] != 1 {
		t.Fatal(j)
	}
	f.count(t, 2, "SELECT COUNT(*) FROM runs")
}

func TestCleanupNotificationSnapshotsAndPendingProtection(t *testing.T) {
	f := setup(t)
	old := f.run(t, f.account, "2026-10-01", "UTC", "signed")
	recent := f.run(t, f.account, "2026-11-28", "UTC", "signed")
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at) VALUES('channel','webhook','test',1,'{}','test',1)`)
	f.exec(t, `INSERT INTO notification_batches(id,trigger,created_at,deadline_at,closed_at) VALUES('mixed','manual',1,2,3)`)
	for _, id := range []int64{old, recent} {
		f.exec(t, `INSERT INTO notification_batch_members(run_id,batch_id,site_id,display_snapshot) VALUES(?,'mixed',?,'{}')`, id, f.site.ID)
	}
	f.exec(t, `INSERT INTO notification_batch_targets(batch_id,channel_id,routing_epoch,filters_json) VALUES('mixed','channel',1,'{}')`)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,batch_id,payload,state,next_attempt_at,created_at) VALUES('summary','channel',1,'summary/mixed','batch.summary','mixed','snapshot','pending',1,1)`)
	f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,batch_id,run_id,payload,state,next_attempt_at,created_at) VALUES('alert','channel',1,'alert/1','run.alert','mixed',?,'snapshot','sent',1,1)`, old)
	j := f.preview(t, Scope{OlderThanDays: 30})
	if j.Eligible != 0 || j.SkipReasons["notifications"] != 1 {
		t.Fatal(j)
	}
	f.exec(t, "UPDATE notification_deliveries SET state='sent',finished_at=3")
	j = f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.process(t)
	f.count(t, 1, "SELECT COUNT(*) FROM runs")
	f.count(t, 1, "SELECT COUNT(*) FROM notification_batch_members")
	f.count(t, 2, "SELECT COUNT(*) FROM notification_deliveries WHERE payload='snapshot'")
	f.count(t, 0, "SELECT COUNT(*) FROM notification_deliveries WHERE run_id IS NOT NULL")
	f.count(t, 1, "SELECT COUNT(*) FROM notification_batches")
	f.foreignKeys(t)
	// Deleting the remaining account must tolerate detached notification history.
	if err := f.DeleteSite(t.Context(), f.site.ID); err != nil {
		t.Fatal(err)
	}
	f.count(t, 0, "SELECT COUNT(*) FROM sites")
	f.count(t, 1, "SELECT COUNT(*) FROM notification_deliveries WHERE id='alert' AND run_id IS NULL")
	f.foreignKeys(t)
}

func TestAutomaticCleanupDeliveryHistoryWithoutRuns(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	notices := notification.Manager{Config: f.Config}
	cutoff := f.Now().Add(-7 * 24 * time.Hour).Unix()
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at) VALUES('channel','webhook','test',1,'{}','test',1)`)
	f.exec(t, `WITH deliveries(id,kind,state,finished,sent,parent) AS (VALUES
		('alert','run.alert','sent',?1-1,?1-1,NULL),
		('failure','channel.test','failed',?1-1,NULL,NULL),
		('canceled','batch.summary','canceled',?1-1,NULL,NULL),
		('pruned','batch.summary','sent',NULL,2,NULL),
		('hidden','channel.test','sent',2,2,NULL),
		('boundary','channel.test','failed',?1,NULL,NULL),
		('recent','channel.test','sent',NULL,?1+1,NULL),
		('recovery','run.recovered','pending',NULL,NULL,'alert'),
		('sending','channel.test','sending',NULL,NULL,NULL),
		('waiting','batch.summary','retry_wait',NULL,NULL,NULL)
	)
	INSERT INTO notification_deliveries(id,channel_id,routing_epoch,revision,event_key,kind,payload,state,next_attempt_at,created_at,finished_at,sent_at,depends_on)
	SELECT id,'channel',1,1,id,kind,'{}',state,1,1,finished,sent,parent FROM deliveries`, cutoff)
	f.exec(t, "UPDATE notification_deliveries SET payload=NULL WHERE id='pruned'")
	f.exec(t, `INSERT INTO notification_delivery_attempts(delivery_id,attempt_no,started_at,finished_at)
		SELECT id,1,1,finished_at FROM notification_deliveries WHERE payload IS NOT NULL`)
	if err := notices.DeleteDelivery(ctx, "hidden"); err != nil {
		t.Fatal(err)
	}
	f.process(t) // Disabled by default.
	f.count(t, 9, "SELECT COUNT(*) FROM notification_deliveries WHERE history_deleted_at IS NULL")
	if _, err := f.SaveSettings(ctx, SettingsInput{Enabled: new(true), RetentionDays: 7, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	f.process(t)
	s, err := f.Settings(ctx)
	if err != nil || s.Last == nil || s.Last.State != "succeeded" || s.Last.Deleted != 0 || s.Last.DeliveriesDeleted != 4 {
		t.Fatal(s.Last, err)
	}
	page, err := notices.Deliveries(ctx, notification.DeliveryFilter{Limit: 10})
	if err != nil || page.Total != 5 || len(page.Items) != 5 {
		t.Fatal(page, err)
	}
	for _, id := range []string{"boundary", "recent", "recovery", "sending", "waiting"} {
		d, err := notices.Delivery(ctx, id)
		if err != nil || d.Payload == nil || len(d.History) != 1 {
			t.Fatal(id, d, err)
		}
	}
	if err := notices.Retry(ctx, "failure"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("removed delivery was still accessible", err)
	}
	if err := notices.Retry(ctx, "boundary"); err != nil {
		t.Fatal("delivery at the cutoff lost its retry", err)
	}
	f.count(t, 5, "SELECT COUNT(*) FROM notification_delivery_attempts")
	f.count(t, 5, "SELECT COUNT(*) FROM notification_deliveries WHERE history_deleted_at IS NOT NULL AND payload IS NULL")
	f.count(t, 1, `SELECT COUNT(*) FROM notification_deliveries d JOIN notification_deliveries p ON d.depends_on=p.id
		WHERE d.id='recovery' AND p.event_key='alert' AND p.state='sent'`)
	f.foreignKeys(t)
}

func TestAutomaticDeliveryCleanupResumesWithOriginalCutoff(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	f.exec(t, `INSERT INTO notification_channels(id,kind,name,enabled,filters_json,rate_key,created_at) VALUES('channel','webhook','test',1,'{}','test',1)`)
	f.exec(t, `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<?)
		INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,payload,state,next_attempt_at,created_at,finished_at)
		SELECT n,'channel',1,n,'batch.summary','{}','failed',1,1,2 FROM seq`, batchSize+2)
	f.exec(t, "UPDATE notification_deliveries SET finished_at=? WHERE id='1'", f.Now().Add(-24*time.Hour).Unix())
	if _, err := f.SaveSettings(ctx, SettingsInput{Enabled: new(true), RetentionDays: 1, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	j, err := f.claim(ctx)
	if err != nil || j.Trigger != "automatic" {
		t.Fatal(j, err)
	}
	if done, err := f.processBatch(ctx, j.ID, j.Owner); done || err != nil {
		t.Fatal(done, err)
	}
	if got := f.job(t, j.ID); got.DeliveriesDeleted != batchSize || got.State != "running" {
		t.Fatal(got)
	}
	f.clock.Add(61) // Reclaim the lease after the cutoff would have moved.
	f.process(t)
	if got := f.job(t, j.ID); got.DeliveriesDeleted != batchSize+1 || got.State != "succeeded" {
		t.Fatal(got)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM notification_deliveries WHERE id='1' AND history_deleted_at IS NULL")
	f.clock.Add(86400)
	f.process(t)
	s, err := f.Settings(ctx)
	if err != nil || s.Last == nil || s.Last.DeliveriesDeleted != 1 {
		t.Fatal(s.Last, err)
	}
}

func TestCleanupSettingsAutomaticCadenceAndPolicyChange(t *testing.T) {
	f := setup(t)
	f.run(t, f.account, "2026-10-01", "UTC", "signed")
	s, err := f.Settings(t.Context())
	if err != nil || s.Enabled || s.RetentionDays != 30 {
		t.Fatal(s, err)
	}
	f.process(t)
	f.count(t, 1, "SELECT COUNT(*) FROM runs")
	s, err = f.SaveSettings(t.Context(), SettingsInput{Enabled: new(true), RetentionDays: 30, Revision: s.Revision})
	if err != nil {
		t.Fatal(err)
	}
	f.process(t)
	s, err = f.Settings(t.Context())
	if err != nil || s.Last == nil || s.Last.Deleted != 1 || s.NextRunAt == nil || *s.NextRunAt != f.Now().Add(24*time.Hour).Unix() {
		t.Fatal(s, err)
	}
	f.run(t, f.account, "2026-10-02", "UTC", "signed")
	f.process(t)
	f.count(t, 1, "SELECT COUNT(*) FROM runs")
	f.clock.Add(86400)
	j, err := f.claim(t.Context())
	if err != nil || j.Trigger != "automatic" {
		t.Fatal(j, err)
	}
	s, err = f.SaveSettings(t.Context(), SettingsInput{Enabled: new(false), RetentionDays: 30, Revision: s.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if done, err := f.processBatch(t.Context(), j.ID, j.Owner); err != nil || !done {
		t.Fatal(done, err)
	}
	if got := f.job(t, j.ID); got.State != "canceled" {
		t.Fatal(got)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM runs")
	// Manual jobs remain available while automatic cleanup is disabled.
	j = f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.process(t)
	f.count(t, 0, "SELECT COUNT(*) FROM runs")
	if _, err = f.SaveSettings(t.Context(), SettingsInput{Enabled: new(true), RetentionDays: 7, Revision: s.Revision - 1}); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
}

func TestCleanupBatchesResumeAndExcludeConcurrentWorkers(t *testing.T) {
	f := setup(t)
	// One account may have many years of historical records.
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := f.Write(t.Context(), func(tx *sql.Tx) error {
		for i := range batchSize + 5 {
			if _, err := tx.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,?,'UTC','manual','signed',1,2)`, f.account.ID, base.AddDate(0, 0, i).Format(time.DateOnly)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	j := f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	claimed, err := f.claim(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.Now = f.Now
	m := Manager{Config: service.Config{Store: other}}
	if next, err := m.claim(t.Context()); err != nil || next.ID != "" {
		t.Fatal("second worker acquired live lease", next, err)
	}
	if done, err := f.processBatch(t.Context(), j.ID, claimed.Owner); err != nil || done {
		t.Fatal(done, err)
	}
	f.count(t, 5, "SELECT COUNT(*) FROM runs")
	f.clock.Add(61)
	reclaimed, err := m.claim(t.Context())
	if err != nil || reclaimed.ID != j.ID || reclaimed.Owner == claimed.Owner {
		t.Fatal(reclaimed, err)
	}
	if done, err := f.processBatch(t.Context(), j.ID, claimed.Owner); err != nil || !done {
		t.Fatal("old worker kept ownership", done, err)
	}
	for {
		done, err := m.processBatch(t.Context(), j.ID, reclaimed.Owner)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	j = f.job(t, j.ID)
	if j.State != "succeeded" || j.Deleted != batchSize+5 {
		t.Fatal(j)
	}
	f.count(t, 0, "SELECT COUNT(*) FROM history_cleanup_items")
	f.foreignKeys(t)
}

func TestCleanupFailureRollsBackBatchAndReportsPartialProgress(t *testing.T) {
	f := setup(t)
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := f.Write(t.Context(), func(tx *sql.Tx) error {
		for i := range batchSize + 1 {
			if _, err := tx.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,?,'UTC','manual','signed',1,2)`, f.account.ID, base.AddDate(0, 0, i).Format(time.DateOnly)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at) SELECT id,'status',1,1,2 FROM runs`)
	f.exec(t, `INSERT INTO verification_tasks(run_id,provider,platform_name,started_at,finished_at) SELECT id,'pigeonw','PigeonW',1,2 FROM runs`)
	j := f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.exec(t, fmt.Sprintf(`CREATE TRIGGER reject_cleanup BEFORE DELETE ON runs WHEN OLD.id>%d BEGIN SELECT RAISE(ABORT,'test fault'); END`, batchSize))
	if err := f.Process(t.Context()); err == nil {
		t.Fatal("expected deletion failure")
	}
	j = f.job(t, j.ID)
	if j.State != "failed" || j.Deleted != batchSize || j.Error != "cleanup_failed" {
		t.Fatal(j)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM runs")
	f.count(t, 1, "SELECT COUNT(*) FROM attempts")
	f.count(t, 1, "SELECT COUNT(*) FROM verification_tasks")
	f.exec(t, "DROP TRIGGER reject_cleanup")
	j = f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.process(t)
	f.count(t, 0, "SELECT COUNT(*) FROM runs")
	f.foreignKeys(t)
}

func TestCleanupPreviewValidationExpiryAndIdempotency(t *testing.T) {
	f := setup(t)
	for _, scope := range []Scope{{}, {OlderThanDays: -1}, {OlderThanDays: 36501}, {OlderThanDays: 30, BeforeDate: "2026-01-01"}, {BeforeDate: "2026-02-30"}, {AccountID: f.account.ID, OlderThanDays: 30}} {
		if _, err := f.Preview(t.Context(), scope); err == nil {
			t.Fatal("invalid scope accepted", scope)
		}
	}
	if _, err := f.Preview(t.Context(), Scope{SiteID: "missing", AccountID: f.account.ID, OlderThanDays: 30}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	f.run(t, f.account, "2026-10-01", "UTC", "signed")
	j := f.preview(t, Scope{OlderThanDays: 30})
	f.clock.Add(900)
	if _, err := f.Start(t.Context(), j.ID); !errors.Is(err, ErrPreviewExpired) {
		t.Fatal(err)
	}
	f.process(t) // The worker garbage-collects expired preview snapshots.
	if _, err := f.Start(t.Context(), j.ID); !errors.Is(err, ErrPreviewExpired) {
		t.Fatal(err)
	}
	j = f.preview(t, Scope{OlderThanDays: 30})
	another := f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.start(t, j)
	if _, err := f.Start(t.Context(), another.ID); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	f.process(t)
	f.start(t, j)
	f.count(t, 1, "SELECT COUNT(*) FROM history_cleanup_jobs WHERE state='succeeded'")
}

func TestCleanupPreservesBalanceAndNewAttemptsAdvance(t *testing.T) {
	f := setup(t)
	id := f.run(t, f.account, "2026-10-01", "UTC", "signed")
	f.exec(t, "UPDATE runs SET submit_version=1 WHERE id=?", id)
	var attempt int64
	if err := f.DB.QueryRow("SELECT MAX(id) FROM attempts").Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	balance := service.AccountBalance{USD: new("1.25"), RateSource: "site"}
	if err := f.SaveCheckinBalance(t.Context(), f.account, attempt, balance); err != nil {
		t.Fatal(err)
	}
	j := f.preview(t, Scope{OlderThanDays: 30})
	f.start(t, j)
	f.process(t)
	f.count(t, 0, "SELECT COUNT(*) FROM attempts")
	id = f.run(t, f.account, "2026-11-29", "UTC", "signed")
	f.exec(t, "UPDATE runs SET submit_version=1 WHERE id=?", id)
	var next int64
	if err := f.DB.QueryRow("SELECT MAX(id) FROM attempts").Scan(&next); err != nil || next <= attempt {
		t.Fatal("attempt ID reused", next, attempt, err)
	}
	balance.USD = new("2.50")
	if err := f.SaveCheckinBalance(t.Context(), f.account, next, balance); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM account_balances WHERE usd='2.50'")
	// A late balance read from deleted history cannot overwrite the new value.
	balance.USD = new("0.01")
	if err := f.SaveCheckinBalance(t.Context(), f.account, attempt, balance); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, "SELECT COUNT(*) FROM account_balances WHERE usd='2.50'")
}

func TestCleanupSessionLeasesProtectAccount(t *testing.T) {
	for _, kind := range []string{"anyrouter", "agentrouter", "sub2api"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			f.run(t, f.account, "2026-10-01", "UTC", "signed")
			switch kind {
			case "anyrouter":
				f.exec(t, `INSERT INTO anyrouter_sessions(account_id,updated_at,owner,lease_until) VALUES(?,1,'live',?)`, f.account.ID, f.Now().Unix()+60)
			case "agentrouter":
				f.exec(t, `INSERT INTO agentrouter_sessions(account_id,owner,lease_until) VALUES(?,'live',?)`, f.account.ID, f.Now().Unix()+60)
			case "sub2api":
				f.exec(t, `INSERT INTO sub2api_sessions(account_id,refresh_owner,lease_until_ms) VALUES(?,'live',?)`, f.account.ID, f.Now().UnixMilli()+60000)
			}
			j := f.preview(t, Scope{OlderThanDays: 30})
			if j.Eligible != 0 || j.SkipReasons["running"] != 1 {
				t.Fatal(j)
			}
			f.clock.Add(61)
			j = f.preview(t, Scope{OlderThanDays: 30})
			f.start(t, j)
			f.process(t)
			f.count(t, 1, "SELECT COUNT(*) FROM "+kind+"_sessions")
		})
	}
}

func TestCleanupCanceledPreviewDoesNotPersist(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Preview(ctx, Scope{OlderThanDays: 30}); err == nil {
		t.Fatal("canceled request created a preview")
	}
	f.count(t, 0, "SELECT COUNT(*) FROM history_cleanup_jobs")
}

func TestCleanupUsesCalendarDaysAcrossDST(t *testing.T) {
	f := setup(t)
	// 00:30 after DST ended: subtracting 24 hours lands on the wrong date.
	f.clock.Store(time.Date(2026, 11, 2, 5, 30, 0, 0, time.UTC).Unix())
	f.run(t, f.account, "2026-10-31", "America/New_York", "signed")
	f.run(t, f.account, "2026-11-01", "America/New_York", "signed")
	j := f.preview(t, Scope{OlderThanDays: 1})
	if j.Eligible != 1 {
		t.Fatal(j)
	}
	f.start(t, j)
	f.process(t)
	f.count(t, 1, "SELECT COUNT(*) FROM runs WHERE target_day='2026-11-01'")
}

func TestCleanupNotificationWorkIsRechecked(t *testing.T) {
	for _, reason := range []string{"open_batch", "unprocessed_change", "pending_delivery", "retry_delivery", "sending_delivery"} {
		t.Run(reason, func(t *testing.T) {
			f := setup(t)
			id := f.run(t, f.account, "2026-10-01", "UTC", "signed")
			j := f.preview(t, Scope{OlderThanDays: 30})
			f.exec(t, `INSERT INTO notification_channels(id,kind,name,filters_json,rate_key,created_at) VALUES('channel','webhook','test','{}','test',1)`)
			f.exec(t, `INSERT INTO notification_batches(id,trigger,created_at,deadline_at,closed_at) VALUES('batch','manual',1,2,3)`)
			f.exec(t, `INSERT INTO notification_batch_members(run_id,batch_id,site_id,display_snapshot) VALUES(?,'batch',?,'{}')`, id, f.site.ID)
			switch reason {
			case "open_batch":
				f.exec(t, `UPDATE notification_batches SET closed_at=NULL`)
			case "unprocessed_change":
				f.exec(t, `INSERT INTO notification_run_changes(run_id,state,reason,remote_day,occurred_at) VALUES(?,'signed','','',1)`, id)
			default:
				state := map[string]string{"pending_delivery": "pending", "retry_delivery": "retry_wait", "sending_delivery": "sending"}[reason]
				f.exec(t, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,event_key,kind,batch_id,run_id,payload,state,next_attempt_at,created_at) VALUES('alert','channel',1,'alert','run.alert','batch',?,'snapshot',?,1,1)`, id, state)
			}
			f.start(t, j)
			f.process(t)
			j = f.job(t, j.ID)
			if j.Deleted != 0 || j.SkipReasons["notifications"] != 1 {
				t.Fatal(j)
			}
			f.count(t, 1, "SELECT COUNT(*) FROM runs")
			f.foreignKeys(t)
		})
	}
}
