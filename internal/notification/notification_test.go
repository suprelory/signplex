package notification

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/storetest"
)

type fixture struct {
	Manager
	dir        string
	clock      *atomic.Int64
	site       service.Site
	accountSeq atomic.Uint64
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := new(atomic.Int64)
	clock.Store(time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC).Unix())
	db.Now = func() time.Time { return time.Unix(clock.Load(), 0) }
	m := Manager{Config: service.Config{Store: db}}
	s, err := m.AddSite(t.Context(), "示例站", "https://example.invalid", "Asia/Shanghai", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{Manager: m, dir: dir, clock: clock, site: s}
}
func (f *fixture) channel(t *testing.T, endpoint string, events ...string) Channel {
	t.Helper()
	if len(events) == 0 {
		events = []string{"batch.summary", "run.alert"}
	}
	c, err := f.SaveChannel(t.Context(), "", ChannelInput{Kind: new("webhook"), Name: new("测试渠道"), Enabled: new(true), Events: &events, Destination: &DestinationEdit{URL: &endpoint, AllowHTTP: new(true), Secret: new("fixture-signing-secret")}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func (f *fixture) run(t *testing.T, site service.Site) int64 {
	t.Helper()
	seq := f.accountSeq.Add(1)
	a, err := f.CreateAccount(t.Context(), site.ID, fmt.Sprintf("账号%d", seq), "", 0, "", service.AccountTokens{Token: fmt.Sprintf("token%d", seq)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.DB.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(?,'2026-11-29',?,'manual','pending',?,?)`, a.ID, site.Timezone, f.Now().Unix(), f.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func (f *fixture) batch(t *testing.T, ids ...int64) string {
	t.Helper()
	var id string
	err := f.Write(t.Context(), func(tx *sql.Tx) error {
		var e error
		id, e = CreateBatch(t.Context(), tx, ids, "manual", f.Now().Unix())
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func (f *fixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.DB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) state(t *testing.T, id int64, state, reason, remote string) {
	t.Helper()
	f.exec(t, `UPDATE runs SET state=?,reason=?,remote_day=NULLIF(?,''),updated_at=?,lease_id=NULL,lease_until=NULL WHERE id=?`, state, reason, remote, f.Now().Unix(), id)
}
func (f *fixture) materialize(t *testing.T) {
	t.Helper()
	if err := f.Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) deliveries(t *testing.T) []Delivery {
	t.Helper()
	p, err := f.Deliveries(t.Context(), DeliveryFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return p.Items
}

func TestBatchSummaryAlertsAndImmutableRetryPayload(t *testing.T) {
	var receivedMu sync.Mutex
	var received []Message
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg Message
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		if r.Header.Get("Idempotency-Key") != msg.EventID || r.Header.Get("X-SignPlex-Signature") == "" {
			t.Error("missing delivery identity/signature")
		}
		receivedMu.Lock()
		received = append(received, msg)
		receivedMu.Unlock()
		w.WriteHeader(204)
	}))
	defer server.Close()
	f := setup(t)
	f.channel(t, server.URL)
	f.channel(t, server.URL)
	ids := []int64{}
	for range 4 {
		ids = append(ids, f.run(t, f.site))
	}
	batch := f.batch(t, ids...)
	f.exec(t, `UPDATE runs SET reward_value='0.25',reward_source='quota_usd',reward_quota=125000 WHERE id=?`, ids[0])
	f.state(t, ids[0], "signed", "", "2026-11-29")
	f.exec(t, `UPDATE runs SET reward_value='99',reward_source='quota_usd' WHERE id IN (?,?)`, ids[1], ids[2])
	f.state(t, ids[1], "already_signed", "", "2026-11-29")
	f.state(t, ids[2], "confirmed", "", "2026-11-29")
	f.state(t, ids[3], "unknown", "date_mismatch", "2026-11-28")
	f.materialize(t)
	if n := len(f.deliveries(t)); n != 2 {
		t.Fatalf("before first pass got %d, want 2 alerts", n)
	}
	f.exec(t, `UPDATE notification_batches SET first_pass_at=? WHERE id=?`, f.Now().Unix(), batch)
	f.materialize(t)
	f.materialize(t)
	if n := len(f.deliveries(t)); n != 4 {
		t.Fatalf("got %d deliveries, want 4", n)
	}
	worker := Worker{Manager: f.Manager}
	for range 4 {
		d, err := worker.claim(t.Context())
		if err != nil || d.id == "" {
			t.Fatal(d, err)
		}
		if err = worker.deliver(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		f.clock.Add(2)
	}
	if len(received) != 4 {
		t.Fatal(len(received))
	}
	for _, msg := range received {
		switch msg.Type {
		case "batch.summary":
			if msg.Counts.Total != 4 || msg.Counts.Signed != 1 || msg.Counts.AlreadySigned != 1 || msg.Counts.Confirmed != 1 || msg.Counts.Unknown != 1 || msg.NewRewardUSD == nil || *msg.NewRewardUSD != "0.25" {
				t.Fatalf("bad summary: %+v", msg)
			}
		case "run.alert":
			if msg.Run.Day != "2026-11-29" || msg.Run.RemoteDay != "2026-11-28" {
				t.Fatal(msg.Run)
			}
		}
	}
	for _, d := range f.deliveries(t) {
		if d.State != "sent" || d.Attempts != 1 {
			t.Fatal(d)
		}
		detail, err := f.Delivery(t.Context(), d.ID)
		if err != nil || len(detail.History) != 1 {
			t.Fatal(detail, err)
		}
	}
}

func TestAlertEpisodesRecoveryDependenciesAndRestart(t *testing.T) {
	f := setup(t)
	f.channel(t, "https://receiver.invalid", "run.alert", "run.recovered")
	id := f.run(t, f.site)
	f.batch(t, id)
	f.state(t, id, "verifying", "date_mismatch", "2026-11-28")
	f.state(t, id, "verifying", "no_record", "2026-11-28")
	f.state(t, id, "unknown", "network", "2026-11-28")
	f.state(t, id, "confirmed", "", "2026-11-29")
	f.materialize(t)
	if n := len(f.deliveries(t)); n != 2 {
		t.Fatal(n)
	}
	w := Worker{Manager: f.Manager}
	d, err := w.claim(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var payload Message
	json.Unmarshal(d.payload, &payload)
	if payload.Type != "run.alert" {
		t.Fatal(payload.Type)
	}
	if err = w.finish(t.Context(), d, Outcome{HTTP: 429, Code: "rate_limited", Retry: true, RetryAfter: 2 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if next, e := w.claim(t.Context()); e != nil || next.id != "" {
		t.Fatal("recovery bypassed dependency/cooldown", next, e)
	}
	var due int64
	if err = f.DB.QueryRow("SELECT next_attempt_at FROM notification_deliveries WHERE id=?", d.id).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if due < f.Now().Unix()+120 {
		t.Fatal(due)
	}
	f.Close()
	db, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Now = f.Now
	f.Store = db
	w.Manager = f.Manager
	f.clock.Store(due + 60)
	retry, err := w.claim(t.Context())
	if err != nil || retry.id != d.id || !bytes.Equal(retry.payload, d.payload) {
		t.Fatal("retry did not preserve identity/body", retry, err)
	}
	if err = w.finish(t.Context(), retry, Outcome{HTTP: 200}); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(2)
	recovered, err := w.claim(t.Context())
	if err != nil || recovered.id == "" {
		t.Fatal(recovered, err)
	}
	json.Unmarshal(recovered.payload, &payload)
	if payload.Type != "run.recovered" {
		t.Fatal(payload.Type)
	}
	if err = w.finish(t.Context(), recovered, Outcome{HTTP: 200}); err != nil {
		t.Fatal(err)
	}
	f.state(t, id, "already_signed", "", "2026-11-29")
	f.materialize(t)
	if len(f.deliveries(t)) != 2 {
		t.Fatal("complete refinement created event")
	}
	f.state(t, id, "unknown", "identity_changed", "")
	f.state(t, id, "verifying", "no_record", "")
	f.state(t, id, "unknown", "network", "")
	f.materialize(t)
	if len(f.deliveries(t)) != 3 {
		t.Fatal("identity correction did not create exactly one new episode")
	}
}

func TestRecoveryIncludesOnlyCurrentReward(t *testing.T) {
	for _, tc := range []struct {
		name, correction string
		legacy           bool
	}{
		{name: "USD reward"},
		{name: "legacy reward", legacy: true},
		{name: "invalidated result", correction: "state"},
		{name: "corrected date", correction: "date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.channel(t, "https://receiver.invalid", "run.alert", "run.recovered")
			id := f.run(t, f.site)
			f.exec(t, `UPDATE sites SET kind='sub2api' WHERE id=?`, f.site.ID)
			f.batch(t, id)
			f.state(t, id, "unknown", "network", "")
			var source *string
			if !tc.legacy {
				source = new("sub2api_usd")
			}
			f.exec(t, `UPDATE runs SET reward_value='25',reward_source=? WHERE id=?`, source, id)
			f.state(t, id, "confirmed", "", "2026-11-29")
			switch tc.correction {
			case "state":
				f.state(t, id, "unknown", "identity_changed", "")
			case "date":
				f.state(t, id, "confirmed", "", "2026-11-28")
			}
			f.materialize(t)
			found := 0
			for _, d := range f.deliveries(t) {
				if d.Kind != "run.recovered" {
					continue
				}
				found++
				detail, err := f.Delivery(t.Context(), d.ID)
				if err != nil {
					t.Fatal(err)
				}
				var msg Message
				if err = json.Unmarshal(detail.Payload, &msg); err != nil || msg.Run == nil {
					t.Fatal(msg, err)
				}
				if tc.correction != "" {
					if msg.Run.RewardValue != nil {
						t.Fatal("recovery reused a corrected result's reward", msg.Run)
					}
				} else if msg.Run.RewardValue == nil || *msg.Run.RewardValue != "25" || msg.Run.RewardSource != "sub2api_usd" || !strings.Contains(renderTelegramHTML(msg), "\n奖励：<code>$25</code>") {
					t.Fatal("recovery lost the committed reward", msg.Run)
				}
				f.exec(t, `UPDATE runs SET reward_value='99' WHERE id=?`, id)
				f.materialize(t)
				again, err := f.Delivery(t.Context(), d.ID)
				if err != nil || !bytes.Equal(detail.Payload, again.Payload) {
					t.Fatal("reward update changed an existing notification", err)
				}
			}
			if found != 1 {
				t.Fatalf("got %d recovery messages, want 1", found)
			}
		})
	}
}

func TestChannelEncryptionRevisionAndCancellation(t *testing.T) {
	f := setup(t)
	c := f.channel(t, "https://receiver.invalid/path?key=private-token")
	public, _ := json.Marshal(c)
	if bytes.Contains(public, []byte("private-token")) || bytes.Contains(public, []byte("fixture-signing-secret")) {
		t.Fatal("secret returned")
	}
	var box []byte
	f.DB.QueryRow("SELECT config_box FROM notification_channels WHERE id=?", c.ID).Scan(&box)
	if bytes.Contains(box, []byte("private-token")) {
		t.Fatal("secret stored unencrypted")
	}
	testID, err := f.TestChannel(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &c.Revision, Name: new("更名")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &c.Revision, Enabled: new(false)}); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	d, err := f.Delivery(t.Context(), testID)
	if err != nil || d.State != "canceled" {
		t.Fatal(d, err)
	}
	run := f.run(t, f.site)
	f.batch(t, run)
	f.state(t, run, "failed", "network", "")
	f.materialize(t)
	var formalID string
	for _, d := range f.deliveries(t) {
		if d.Kind == "run.alert" {
			formalID = d.ID
		}
	}
	rotated, err := f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &renamed.Revision, Destination: &DestinationEdit{Secret: new("new-signature")}})
	if err != nil {
		t.Fatal(err)
	}
	d, err = f.Delivery(t.Context(), formalID)
	if err != nil || d.State != "pending" {
		t.Fatal("signature rotation canceled formal message", d, err)
	}
	updated, err := f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &rotated.Revision, Destination: &DestinationEdit{URL: new("https://other.invalid")}})
	if err != nil {
		t.Fatal(err)
	}
	d, err = f.Delivery(t.Context(), formalID)
	if err != nil || d.State != "canceled" || d.Retryable {
		t.Fatal(d, err)
	}
	disabled, err := f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &updated.Revision, Enabled: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.TestChannel(t.Context(), c.ID); err != nil {
		t.Fatal("disabled channel test refused", err)
	}
	if err = f.DeleteChannel(t.Context(), c.ID, disabled.Revision); err != nil {
		t.Fatal(err)
	}
	if err = f.DB.QueryRow("SELECT config_box FROM notification_channels WHERE id=?", c.ID).Scan(&box); err != nil || len(box) != 0 {
		t.Fatal("deleted credentials retained", err)
	}
}

func TestConcurrentClaimsLeaseRecoveryAndRetryBudget(t *testing.T) {
	f := setup(t)
	c := f.channel(t, "https://receiver.invalid")
	id, err := f.TestChannel(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Open(t.Context(), f.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.Now = f.Now
	workers := []Worker{{Manager: f.Manager}, {Manager: Manager{Config: service.Config{Store: second}}}}
	claims := make(chan deliveryClaim, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, worker := range workers {
		wg.Go(func() { d, e := worker.claim(t.Context()); claims <- d; errs <- e })
	}
	wg.Wait()
	close(claims)
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	count := 0
	for d := range claims {
		if d.id != "" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("claimed %d times", count)
	}
	f.clock.Add(31)
	if err := workers[1].Materialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d, e := workers[1].claim(t.Context()); e != nil || d.id != "" {
		t.Fatal("expired lease skipped recovery delay", d, e)
	}
	detail, err := f.Delivery(t.Context(), id)
	if err != nil || detail.State != "retry_wait" || detail.History[0].Error != "response_unknown" {
		t.Fatal(detail, err)
	}
	f.clock.Store(detail.NextAttempt + 1)
	for attempt := 2; attempt <= 6; attempt++ {
		d, e := workers[1].claim(t.Context())
		if e != nil || d.id != id || d.cycle != attempt {
			t.Fatal(d, e)
		}
		if e = workers[1].finish(t.Context(), d, Outcome{Code: "network", Retry: true}); e != nil {
			t.Fatal(e)
		}
		detail, e = f.Delivery(t.Context(), id)
		if e != nil {
			t.Fatal(e)
		}
		f.clock.Store(detail.NextAttempt + 1)
	}
	if detail.State != "failed" || detail.Attempts != 6 || !detail.Retryable {
		t.Fatal(detail)
	}
	if err = f.Retry(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err = f.Retry(t.Context(), id); !errors.Is(err, ErrRetry) {
		t.Fatal("simultaneous manual retry accepted twice", err)
	}
	if d, e := workers[0].claim(t.Context()); e != nil || d.id != "" {
		t.Fatal("manual retry bypassed rate limit", d, e)
	}
	f.clock.Add(1)
	d, err := workers[0].claim(t.Context())
	if err != nil || d.id != id || d.cycle != 1 || d.attempt != 7 {
		t.Fatal(d, err)
	}
}

func TestScopeDeadlineRollbackAndRetention(t *testing.T) {
	f := setup(t)
	c := f.channel(t, "https://receiver.invalid")
	ids := []string{f.site.ID}
	selected, err := f.SaveChannel(t.Context(), c.ID, ChannelInput{Revision: &c.Revision, SiteScope: new("selected"), SiteIDs: &ids, HideAccount: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	_ = selected
	other, err := f.AddSite(t.Context(), "其他站", "https://other.invalid", "America/New_York", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.run(t, f.site), f.run(t, other)
	rollback := errors.New("rollback")
	err = f.Write(t.Context(), func(tx *sql.Tx) error {
		if _, e := CreateBatch(t.Context(), tx, []int64{a, b}, "manual", f.Now().Unix()); e != nil {
			return e
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var count int
	f.DB.QueryRow("SELECT COUNT(*) FROM notification_batch_members").Scan(&count)
	if count != 0 {
		t.Fatal("rollback left members")
	}
	batch := f.batch(t, a, b)
	if batch == "" {
		t.Fatal("missing batch")
	}
	f.materialize(t)
	if len(f.deliveries(t)) != 0 {
		t.Fatal("premature summary")
	}
	f.clock.Add(901)
	f.materialize(t)
	page := f.deliveries(t)
	if len(page) != 1 {
		t.Fatal(page)
	}
	detail, err := f.Delivery(t.Context(), page[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var msg Message
	if err = json.Unmarshal(detail.Payload, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Counts.Total != 1 || msg.Counts.Pending != 1 || len(msg.Sites) != 1 || msg.Sites[0].Runs[0].Account != fmt.Sprintf("#%d", a) {
		t.Fatal(msg)
	}
	w := Worker{Manager: f.Manager}
	d, err := w.claim(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = w.finish(t.Context(), d, Outcome{HTTP: 204}); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(31 * 24 * 3600)
	if err := f.prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	detail, err = f.Delivery(t.Context(), d.id)
	if err != nil || detail.Payload != nil || len(detail.History) != 0 || detail.Retryable {
		t.Fatal(detail, err)
	}
	f.state(t, a, "unknown", "network", "")
	f.materialize(t)
	if len(f.deliveries(t)) != 2 {
		t.Fatal("late alert lost after cleanup")
	}
	f.state(t, a, "confirmed", "", "2026-11-29")
	f.materialize(t)
	if len(f.deliveries(t)) != 2 {
		t.Fatal("unexpected summary/recovery")
	}
}

func TestReceiverDoesNotHoldDatabaseAndChangedDestinationNeverSends(t *testing.T) {
	f := setup(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release; w.WriteHeader(204) }))
	defer server.Close()
	c := f.channel(t, server.URL)
	f.TestChannel(t.Context(), c.ID)
	worker := Worker{Manager: f.Manager}
	d, err := worker.claim(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- worker.deliver(t.Context(), d) }()
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err = f.SaveChannel(ctx, c.ID, ChannelInput{Revision: &c.Revision, Destination: &DestinationEdit{URL: new("https://new.invalid")}})
	close(release)
	if err != nil {
		t.Fatal("network held database transaction", err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	detail, err := f.Delivery(t.Context(), d.id)
	if err != nil || detail.State != "canceled" {
		t.Fatal("late response resurrected canceled delivery", detail, err)
	}
	if err = worker.deliver(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func TestMessageTruncationAndUntrustedReward(t *testing.T) {
	runs := []RunView{}
	for i := range 700 {
		runs = append(runs, RunView{ID: int64(i + 1), SiteID: "one", Site: strings.Repeat("站", 100), Account: strings.Repeat("账", 100), Kind: "custom-http", Day: "2026-11-29", Timezone: "Asia/Shanghai", State: "signed", Reason: "private-response", RewardValue: new("secret-from-upstream"), RewardSource: "custom_raw", newly: true})
	}
	msg := summaryMessage("batch", "scheduled", time.Now().Unix(), runs, false)
	msg.EventID = "event"
	raw, err := encodeMessage(msg)
	if err != nil || len(raw) > 64<<10 {
		t.Fatal(len(raw), err)
	}
	if bytes.Contains(raw, []byte("private-response")) || bytes.Contains(raw, []byte("secret-from-upstream")) {
		t.Fatal("untrusted content leaked")
	}
	if err = json.Unmarshal(raw, &msg); err != nil {
		t.Fatal(err)
	}
	if !msg.Truncated || msg.Counts.Total != 700 || msg.OmittedCount == 0 {
		t.Fatal(msg.Counts, msg.OmittedCount)
	}
	text := renderWeComMarkdown(msg)
	if len(text) > 3800 || !strings.Contains(text, "700/700 完成") || !strings.Contains(text, "另有") {
		t.Fatal(text)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSendMaskedSummary(t *testing.T) {
	now := time.Unix(1795910400, 0)
	runs := []RunView{
		{ID: 812, SiteID: "s", Site: "星河 API", Account: "工作账号", State: "needs_action", Reason: "auth_invalid", Day: "2026-12-26", Timezone: "UTC"},
		{ID: 809, SiteID: "s", Site: "星河 API", Account: "主账号", State: "already_signed", Day: "2026-12-26", Timezone: "UTC"},
	}
	msg := summaryMessage("batch", "scheduled", now.Unix(), runs, true)
	msg.EventID = "summary"
	payload, err := encodeMessage(msg)
	if err != nil {
		t.Fatal(err)
	}
	dest := Destination{URL: "https://example.invalid/hook", ChatID: "-100", BotToken: "123:fixture"}
	for _, kind := range []string{"telegram", "dingtalk", "wecom", "feishu", "webhook"} {
		t.Run(kind, func(t *testing.T) {
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(body, []byte("工作账号")) || bytes.Contains(body, []byte("主账号")) {
					t.Fatal("account name in masked request")
				}
				if kind == "webhook" {
					if !bytes.Equal(body, payload) {
						t.Fatal("webhook changed the queued JSON")
					}
				} else {
					// JSON preserves the blank line between account paragraphs.
					for _, field := range []string{"站点：星河 API", "#812", "凭据无效", `\n\n任务：`, "#809"} {
						if bytes.Count(body, []byte(field)) != 1 {
							t.Errorf("expected one %q in %s", field, body)
						}
					}
				}
				const reply = `{"ok":true,"result":{"message_id":81},"code":0,"errcode":0}`
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			if out := send(t.Context(), kind, dest, payload, now, transport); out.Code != "" {
				t.Fatal(out)
			}
		})
	}
}

func TestSendWireFormatsAndBusinessErrors(t *testing.T) {
	now := time.Unix(1795910400, 0)
	payload := []byte(`{"schema_version":1,"event_id":"fixed-event","type":"channel.test","occurred_at":"2026-11-29T00:00:00Z","batch_id":null}`)
	cases := []struct {
		kind, reply, code string
		retry             bool
	}{
		{"webhook", "", "", false}, {"telegram", `{"ok":true,"result":{"message_id":81}}`, "", false},
		{"feishu", `{"code":0}`, "", false}, {"feishu", `{"StatusCode":0}`, "", false}, {"dingtalk", `{"errcode":0}`, "", false}, {"wecom", `{"errcode":0}`, "", false},
		{"telegram", `{"ok":false,"error_code":429,"description":"private-token","parameters":{"retry_after":180}}`, "rate_limited", true},
		{"feishu", `{"code":19021,"msg":"private-token"}`, "invalid_credentials", false}, {"dingtalk", `{"errcode":130101}`, "rate_limited", true}, {"wecom", `{"errcode":45009}`, "rate_limited", true},
		{"telegram", `{"ok":true}`, "protocol_error", false}, {"wecom", `{}`, "protocol_error", false}, {"feishu", `{"code":10,"StatusCode":0}`, "provider_rejected", false},
	}
	for _, tc := range cases {
		t.Run(tc.kind+tc.reply, func(t *testing.T) {
			d := Destination{URL: "https://example.invalid/hook?key=fixture", BotToken: "123:fixture", ChatID: "-100", ThreadID: 12, Secret: "secret", Bearer: "bearer", Keyword: "SignPlex"}
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				var data map[string]json.RawMessage
				if err := json.Unmarshal(body, &data); err != nil {
					t.Fatal(err)
				}
				switch tc.kind {
				case "webhook":
					if !bytes.Equal(body, payload) || r.Header.Get("Authorization") != "Bearer bearer" || r.Header.Get("Idempotency-Key") != "fixed-event" {
						t.Error("webhook contract")
					}
				case "telegram":
					if r.URL.Host != "api.telegram.org" || r.URL.Path != "/bot123:fixture/sendMessage" || string(data["chat_id"]) != `"-100"` || string(data["message_thread_id"]) != "12" || string(data["parse_mode"]) != `"HTML"` {
						t.Error("telegram contract")
					}
				case "feishu":
					if string(data["msg_type"]) != `"interactive"` || len(data["card"]) == 0 || string(data["sign"]) != `"FyKq9Tbh0puAios54tpqgAd9SPKvQNs0QvKu2wX+Lms="` || string(data["timestamp"]) != `"1795910400"` {
						t.Error("feishu contract")
					}
				case "dingtalk":
					if r.URL.Query().Get("timestamp") != "1795910400000" || r.URL.Query().Get("sign") != "BN4K6IAyoYp6iBxdk5XSUN0zpA9jv8CR4RQfq472Ntw=" || string(data["msgtype"]) != `"markdown"` || len(data["markdown"]) == 0 {
						t.Error("dingtalk contract")
					}
				case "wecom":
					if string(data["msgtype"]) != `"markdown"` || len(data["markdown"]) == 0 {
						t.Error("wecom contract")
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			})
			out := send(t.Context(), tc.kind, d, payload, now, transport)
			if out.Code != tc.code || out.Retry != tc.retry {
				t.Fatal(out)
			}
			if tc.kind == "telegram" && out.RetryAfter != 0 && out.RetryAfter != 180*time.Second {
				t.Fatal(out)
			}
		})
	}
}

func TestSendRedirectAndHTTPRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer server.Close()
	out := send(t.Context(), "webhook", Destination{URL: server.URL}, []byte(`{"type":"channel.test"}`), time.Now(), nil)
	if out.Code != "redirect_refused" || calls.Load() != 1 {
		t.Fatal(out, calls.Load())
	}
	for _, status := range []int{408, 429, 500, 401} {
		out = send(t.Context(), "webhook", Destination{URL: server.URL}, []byte(`{"type":"channel.test"}`), time.Now(), roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": []string{"120"}}, Body: io.NopCloser(strings.NewReader("private-key"))}, nil
		}))
		if out.Retry != (status != 401) || out.RetryAfter != 120*time.Second {
			t.Fatal(out)
		}
	}
}

func TestTelegramHTTP429RetryAfterAndWebhookSignature(t *testing.T) {
	now := time.Unix(1795910400, 0)
	payload := []byte(`{"schema_version":1,"event_id":"fixed","type":"channel.test","batch_id":null}`)
	out := send(t.Context(), "telegram", Destination{BotToken: "123:fixture", ChatID: "-100"}, payload, now, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"30"}}, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":429,"parameters":{"retry_after":240}}`))}, nil
	}))
	if out.Code != "rate_limited" || !out.Retry || out.RetryAfter != 240*time.Second {
		t.Fatal(out)
	}
	out = send(t.Context(), "webhook", Destination{URL: "https://receiver.invalid", Secret: "secret"}, payload, now, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Equal(body, payload) || r.Header.Get("X-SignPlex-Timestamp") != "1795910400" || r.Header.Get("X-SignPlex-Signature") != "v1=661764c7ed60f4968e5b313eff42de200b00a7ee8a185cd17cfe3ec301a57545" {
			t.Error("webhook signature vector mismatch", r.Header.Get("X-SignPlex-Signature"))
		}
		return &http.Response{StatusCode: 204, Header: make(http.Header), Body: http.NoBody}, nil
	}))
	if out.Code != "" {
		t.Fatal(out)
	}
}

func TestSharedRobotLimitAndIndependentDestination(t *testing.T) {
	f := setup(t)
	create := func(endpoint string) Channel {
		t.Helper()
		c, e := f.SaveChannel(t.Context(), "", ChannelInput{Kind: new("wecom"), Name: new("机器人"), Destination: &DestinationEdit{URL: &endpoint}})
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	first := create("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=one")
	second := create("https://qyapi.weixin.qq.com:443/cgi-bin/webhook/send?key=one")
	other := create("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=two")
	for _, c := range []Channel{first, second, other} {
		if _, e := f.TestChannel(t.Context(), c.ID); e != nil {
			t.Fatal(e)
		}
	}
	w := Worker{Manager: f.Manager}
	a, e := w.claim(t.Context())
	if e != nil || a.id == "" {
		t.Fatal(a, e)
	}
	b, e := w.claim(t.Context())
	if e != nil || b.id == "" || a.channel.rateKey == b.channel.rateKey {
		t.Fatal("shared robot limit did not isolate destinations", a, b, e)
	}
	if d, e := w.claim(t.Context()); e != nil || d.id != "" {
		t.Fatal("shared robot limit bypassed", d, e)
	}
	if e = w.finish(t.Context(), a, Outcome{HTTP: 200}); e != nil {
		t.Fatal(e)
	}
	if e = w.finish(t.Context(), b, Outcome{HTTP: 200}); e != nil {
		t.Fatal(e)
	}
	f.clock.Add(4)
	if d, e := w.claim(t.Context()); e != nil || d.id == "" {
		t.Fatal("shared robot did not resume", d, e)
	}
}

func TestFailedAlertCancelsDependentRecoveryAndPauseIsSilent(t *testing.T) {
	f := setup(t)
	f.channel(t, "https://receiver.invalid", "run.alert", "run.recovered")
	id := f.run(t, f.site)
	f.batch(t, id)
	f.state(t, id, "unknown", "paused", "")
	f.materialize(t)
	if len(f.deliveries(t)) != 0 {
		t.Fatal("pause alerted")
	}
	f.state(t, id, "unknown", "network", "")
	f.state(t, id, "confirmed", "", "2026-11-29")
	f.materialize(t)
	w := Worker{Manager: f.Manager}
	d, e := w.claim(t.Context())
	if e != nil || d.id == "" {
		t.Fatal(d, e)
	}
	if e = w.finish(t.Context(), d, Outcome{HTTP: 403, Code: "invalid_credentials"}); e != nil {
		t.Fatal(e)
	}
	for _, dependent := range f.deliveries(t) {
		if dependent.Kind == "run.recovered" && dependent.State != "canceled" {
			t.Fatal("failure did not atomically cancel recovery", dependent)
		}
	}
	if next, e := w.claim(t.Context()); e != nil || next.id != "" {
		t.Fatal(next, e)
	}
	for _, d := range f.deliveries(t) {
		if d.Kind == "run.recovered" && d.State != "canceled" {
			t.Fatal("recovery survived failed alert", d)
		}
	}
}
