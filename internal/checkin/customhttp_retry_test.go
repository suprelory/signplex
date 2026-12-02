package checkin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/notification"
	"signplex/internal/service"
)

func automaticCustomRun(t *testing.T, f *fixture, run Run) Run {
	t.Helper()
	if run.NextTry == nil {
		t.Fatal("missing retry time", run)
	}
	f.clock.Store(*run.NextTry)
	batch, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 {
		t.Fatal(batch, err)
	}
	return batch.Accounts[0]
}

func TestCustomHTTPFullRetryBudget(t *testing.T) {
	for _, query := range []bool{true, false} {
		for _, method := range []string{"GET", "POST"} {
			t.Run(fmt.Sprint(query, method), func(t *testing.T) {
				var submits, reads atomic.Int32
				var succeeds atomic.Bool
				c := customConfig()
				c.Submit.Request.Method = method
				if !query {
					c.Status = nil
				}
				f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/prefix/state" {
						reads.Add(1)
						io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
						return
					}
					submits.Add(1)
					if succeeds.Load() {
						io.WriteString(w, `{"success":true,"data":{"reward":500000}}`)
					} else {
						abortResponse(w)
					}
				}, c)
				a := f.customAccount(t, "A", "sid=secret")
				r := runOne(t, f.Runner, a)
				id := r.ID
				for attempt := 1; attempt <= 3; attempt++ {
					if r.State != "failed" || r.Reason != "network" || r.RetryCount != attempt || r.ExecutionCount != attempt || submits.Load() != int32(attempt) || r.ID != id {
						t.Fatal(r, submits.Load())
					}
					if attempt == 3 {
						if r.NextTry != nil {
							t.Fatal("retry budget exceeded", r)
						}
						break
					}
					delay := int64(60)
					if attempt == 2 {
						delay = 300
					}
					if r.NextTry == nil || *r.NextTry != f.Now().Unix()+delay {
						t.Fatal("wrong backoff", r)
					}
					if b, err := f.Execute(t.Context(), "", "", true); err != nil || len(b.Accounts) != 0 {
						t.Fatal("early automatic execution", b, err)
					}
					r = automaticCustomRun(t, f, r)
				}
				if b, err := f.Execute(t.Context(), "", "", true); err != nil || len(b.Accounts) != 0 {
					t.Fatal("exhausted task was scheduled again", b, err)
				}
				succeeds.Store(true)
				r, err := f.Retry(t.Context(), r.ID)
				if err != nil || r.State != "signed" || r.ExecutionCount != 4 || r.RetryCount != 0 || r.RewardValue == nil || *r.RewardValue != "1" {
					t.Fatal(r, err)
				}
				if again := runOne(t, f.Runner, a); again.NewlySigned || submits.Load() != 4 {
					t.Fatal("local success did not stop requests", again)
				}
				if query && reads.Load() != 4 || !query && reads.Load() != 0 {
					t.Fatal("status was not checked once per execution", reads.Load())
				}
				history, err := f.History(t.Context(), "", "", "", id)
				if err != nil {
					t.Fatal(err)
				}
				if history[0].Attempts[1].NetworkCause != "connection_closed" {
					t.Fatal("missing network diagnostic", history)
				}
			})
		}
	}
}

func TestCustomHTTPStatusFailureNeverSubmits(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var submits atomic.Int32
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			submits.Add(1)
			io.WriteString(w, `{"success":true}`)
			return
		}
		if fail.Load() {
			w.WriteHeader(503)
			io.WriteString(w, `{}`)
			return
		}
		io.WriteString(w, `{"success":true,"data":{"checked":false}}`)
	}, customConfig())
	a := f.customAccount(t, "A", "sid=secret")
	r := runOne(t, f.Runner, a)
	if r.State != "failed" || r.NextTry == nil || submits.Load() != 0 {
		t.Fatal(r)
	}
	fail.Store(false)
	r = automaticCustomRun(t, f, r)
	if r.State != "signed" || submits.Load() != 1 {
		t.Fatal(r)
	}
}

func TestCustomHTTPRetryRespectsRateLimitAndDay(t *testing.T) {
	var calls atomic.Int32
	c := customConfig()
	c.Status = nil
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
	}, c)
	a := f.customAccount(t, "A", "sid=secret")
	r := runOne(t, f.Runner, a)
	if r.NextTry == nil || *r.NextTry != f.Now().Unix()+120 {
		t.Fatal(r)
	}
	if _, err := f.Retry(t.Context(), r.ID); err != nil || calls.Load() != 1 {
		t.Fatal("manual retry bypassed rate limit", err)
	}
	f.clock.Store(time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC).Unix())
	batch, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].Reason != "past_day" || batch.Accounts[0].NextTry != nil || calls.Load() != 1 {
		t.Fatal("past-day task was submitted", batch, err)
	}
	if _, err := f.Retry(t.Context(), r.ID); err != nil || calls.Load() != 1 {
		t.Fatal("manual retry submitted a past-day task", err)
	}
	r = runOne(t, f.Runner, a)
	if r.Day != "2026-11-28" || r.ID == batch.Accounts[0].ID || calls.Load() != 2 {
		t.Fatal("next-day execution failed", r)
	}
}

func TestCustomHTTPConcurrentRetryAndLateResponse(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var sends atomic.Int32
	c := customConfig()
	c.Status = nil
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if sends.Add(1) == 1 {
			close(started)
			<-release
			io.WriteString(w, `{"success":true,"data":{"reward":999999}}`)
		} else {
			io.WriteString(w, `{"success":true,"data":{"reward":250000}}`)
		}
	}, c)
	defer closeIfOpen(release)
	a := f.customAccount(t, "A", "sid=secret")
	done := make(chan error, 1)
	go func() { _, err := f.Execute(context.Background(), "", a.ID, false); done <- err }()
	<-started
	batch, err := f.Execute(t.Context(), "", a.ID, false)
	if err != nil || len(batch.Accounts) != 1 || sends.Load() != 1 {
		t.Fatal("concurrent manual execution submitted", batch, err)
	}
	r := batch.Accounts[0]
	if _, err := f.Retry(t.Context(), r.ID); err != nil || sends.Load() != 1 {
		t.Fatal("concurrent retry submitted", err)
	}
	f.clock.Add(91)
	batch, err = f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].NextTry == nil {
		t.Fatal(batch, err)
	}
	r = automaticCustomRun(t, f, batch.Accounts[0])
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	final, err := get(t.Context(), f.DB, r.ID)
	if err != nil || final.State != "signed" || final.RewardValue == nil || *final.RewardValue != "0.5" || sends.Load() != 2 {
		t.Fatal("stale result overwrote retry", final, err)
	}
}

func closeIfOpen(c chan struct{}) {
	select {
	case <-c:
	default:
		close(c)
	}
}

func TestCustomHTTPRetryNotifications(t *testing.T) {
	for _, succeeds := range []bool{true, false} {
		t.Run(fmt.Sprint(succeeds), func(t *testing.T) {
			var sends atomic.Int32
			c := customConfig()
			c.Status = nil
			f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if sends.Add(1) > 1 && succeeds {
					io.WriteString(w, `{"success":true}`)
				} else {
					abortResponse(w)
				}
			}, c)
			a := f.customAccount(t, "A", "sid=secret")
			m := notificationManager(t, f)
			r := runOne(t, f.Runner, a)
			for r.NextTry != nil {
				if err := m.Materialize(t.Context()); err != nil {
					t.Fatal(err)
				}
				p, err := m.Deliveries(t.Context(), notification.DeliveryFilter{Limit: 10})
				if err != nil || len(p.Items) != 0 {
					t.Fatal("intermediate failure sent notification", p, err)
				}
				r = automaticCustomRun(t, f, r)
			}
			if err := m.Materialize(t.Context()); err != nil {
				t.Fatal(err)
			}
			p, err := m.Deliveries(t.Context(), notification.DeliveryFilter{Limit: 10})
			want := 2
			if succeeds {
				want = 1
			}
			if err != nil || len(p.Items) != want {
				t.Fatal("missing final notification", p, err)
			}
			for _, d := range p.Items {
				if d.Kind != "batch.summary" {
					continue
				}
				detail, err := m.Delivery(t.Context(), d.ID)
				if err != nil {
					t.Fatal(err)
				}
				var msg notification.Message
				if err := json.Unmarshal(detail.Payload, &msg); err != nil {
					t.Fatal(err)
				}
				if succeeds && msg.Counts.Signed != 1 || !succeeds && msg.Counts.Failed != 1 || strings.Contains(string(detail.Payload), "sid=secret") {
					t.Fatal(msg)
				}
			}
		})
	}
}

func TestCustomHTTPLegacyPastDayRecoveryDoesNotSubmit(t *testing.T) {
	var requests atomic.Int32
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }, customConfig())
	a := f.customAccount(t, "A", "sid=secret")
	items, err := f.manual(t.Context(), "", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.Exec("UPDATE runs SET state='failed',reason='no_record',submit_version=1,next_try_at=0 WHERE id=?", items[0].id); err != nil {
		t.Fatal(err)
	}
	f.clock.Store(time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC).Unix())
	batch, err := f.Execute(t.Context(), "", "", true)
	if err != nil || len(batch.Accounts) != 1 || batch.Accounts[0].Reason != "past_day" || batch.Accounts[0].NextTry != nil || requests.Load() != 0 {
		t.Fatal(batch, err, requests.Load())
	}
}

func TestCustomHTTPRetryDeadlineSummaryStaysPending(t *testing.T) {
	c := customConfig()
	c.Status = nil
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1800")
		w.WriteHeader(429)
	}, c)
	a := f.customAccount(t, "A", "sid=secret")
	m := notificationManager(t, f)
	r := runOne(t, f.Runner, a)
	f.clock.Add(901)
	if err := m.Materialize(t.Context()); err != nil {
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
	if err := json.Unmarshal(d.Payload, &msg); err != nil || msg.Counts.Pending != 1 || msg.Counts.Failed != 0 || msg.Sites[0].Runs[0].NextTry == nil || *msg.Sites[0].Runs[0].NextTry != *r.NextTry {
		t.Fatal(msg, err)
	}
}

func TestCustomHTTPSuccessResponseCannotConfirmReplacedCredentials(t *testing.T) {
	var f *fixture
	var a service.Account
	c := customConfig()
	c.Status = nil
	f = customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{CustomCredentials: map[string]string{"cookie": "sid=new"}}); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"success":true,"data":{"reward":500000}}`)
	}, c)
	a = f.customAccount(t, "A", "sid=old")
	r := runOne(t, f.Runner, a)
	if r.State != "failed" || r.Reason != "credential_changed" || r.RewardValue != nil || r.NewlySigned || r.justSucceeded {
		t.Fatal("old identity credited after credential replacement", r)
	}
}

func TestCustomHTTPRetryDoesNotSchedulePastMidnight(t *testing.T) {
	c := customConfig()
	c.Status = nil
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) { abortResponse(w) }, c)
	f.clock.Store(time.Date(2026, 11, 27, 23, 59, 30, 0, time.UTC).Unix())
	a := f.customAccount(t, "A", "sid=secret")
	r := runOne(t, f.Runner, a)
	if r.State != "failed" || r.Reason != "network" || r.NextTry != nil {
		t.Fatal("retry scheduled on the next business day", r)
	}
}
