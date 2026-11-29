package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"signplex/internal/diagnostics"
	"signplex/internal/secret"
)

type Worker struct {
	Manager
	// Transport is an optional test transport; configured proxies take precedence.
	Transport http.RoundTripper
}
type deliveryClaim struct {
	id, owner      string
	channel        Channel
	payload        []byte
	attempt, cycle int
	revision       *int
}

var backoffs = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}

func nextAttempt(now time.Time, attempt int, minimum time.Duration) int64 {
	delay := backoffs[min(max(attempt-1, 0), len(backoffs)-1)]
	delay += time.Duration(rand.Int64N(int64(delay/10) + 1))
	delay = max(delay, minimum)
	return now.Add(delay).Unix() + 1
}

func (w Worker) claim(ctx context.Context) (d deliveryClaim, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now()
		stamp := now.Unix()
		// A process can die after the receiver accepted a request. Keep that uncertainty
		// in the attempt history and reuse the immutable event ID on retry.
		if _, e := tx.ExecContext(ctx, `UPDATE notification_delivery_attempts SET finished_at=?,error_code='response_unknown' WHERE finished_at IS NULL AND delivery_id IN (SELECT id FROM notification_deliveries WHERE state='sending' AND lease_until<=?)`, stamp, stamp); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=CASE WHEN cycle_attempts>=6 THEN 'failed' ELSE 'retry_wait' END,finished_at=CASE WHEN cycle_attempts>=6 THEN ? END,last_error_code='response_unknown',next_attempt_at=?+CASE cycle_attempts WHEN 1 THEN 30 WHEN 2 THEN 120 WHEN 3 THEN 600 WHEN 4 THEN 3600 ELSE 21600 END,lease_owner=NULL,lease_until=NULL WHERE state='sending' AND lease_until<=?`, stamp, stamp, stamp); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='canceled',finished_at=?,last_error_code='dependency_failed' WHERE state IN ('pending','retry_wait') AND depends_on IN (SELECT id FROM notification_deliveries WHERE state IN ('failed','canceled'))`, stamp); e != nil {
			return e
		}
		var id string
		e := tx.QueryRowContext(ctx, `SELECT d.id FROM notification_deliveries d JOIN notification_channels c ON c.id=d.channel_id JOIN notification_rate_limits l ON l.rate_key=c.rate_key
   WHERE d.state IN ('pending','retry_wait') AND d.next_attempt_at<=? AND d.payload IS NOT NULL
   AND c.deleted_at IS NULL AND c.routing_epoch=d.routing_epoch AND ((d.kind='channel.test' AND d.revision=c.revision) OR (d.kind<>'channel.test' AND c.enabled=1))
   AND l.next_at<=? AND l.cooldown_until<=?
   AND NOT EXISTS(SELECT 1 FROM notification_deliveries active WHERE active.channel_id=d.channel_id AND active.state='sending')
   AND (d.depends_on IS NULL OR EXISTS(SELECT 1 FROM notification_deliveries parent WHERE parent.id=d.depends_on AND parent.state='sent'))
   ORDER BY CASE d.kind WHEN 'run.alert' THEN 0 WHEN 'run.recovered' THEN 1 ELSE 2 END,d.created_at,d.id LIMIT 1`, stamp, stamp, stamp).Scan(&id)
		if e == sql.ErrNoRows {
			return nil
		}
		if e != nil {
			return e
		}
		var channelID string
		if e = tx.QueryRowContext(ctx, `SELECT channel_id,payload,attempts,cycle_attempts,revision FROM notification_deliveries WHERE id=?`, id).Scan(&channelID, &d.payload, &d.attempt, &d.cycle, &d.revision); e != nil {
			return e
		}
		d.channel, e = w.channel(ctx, tx, channelID)
		if e != nil {
			return e
		}
		d.id, d.owner, d.attempt, d.cycle = id, secret.ID(), d.attempt+1, d.cycle+1
		if _, e = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='sending',attempts=?,cycle_attempts=?,lease_owner=?,lease_until=?,finished_at=NULL WHERE id=?`, d.attempt, d.cycle, d.owner, stamp+30, id); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO notification_delivery_attempts(delivery_id,attempt_no,started_at) VALUES(?,?,?)`, id, d.attempt, stamp); e != nil {
			return e
		}
		spacing := int64(1)
		if d.channel.Kind == "wecom" || d.channel.Kind == "dingtalk" {
			spacing = 3
		}
		_, e = tx.ExecContext(ctx, `UPDATE notification_rate_limits SET next_at=? WHERE rate_key=?`, now.Add(time.Duration(spacing)*time.Second).Unix()+1, d.channel.rateKey)
		return e
	})
	return
}

func (w Worker) finish(ctx context.Context, d deliveryClaim, out Outcome) error {
	return w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now()
		state := "sent"
		var sent, finished *int64
		next := now.Unix()
		finished = new(next)
		if out.Code != "" {
			state = "failed"
			if out.Retry && d.cycle < 6 {
				state = "retry_wait"
				finished = nil
				next = nextAttempt(now, d.cycle, out.RetryAfter)
			}
		} else {
			sent = new(now.Unix())
		}
		res, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=?,next_attempt_at=?,last_http=NULLIF(?,0),last_error_code=?,sent_at=?,finished_at=?,lease_owner=NULL,lease_until=NULL WHERE id=? AND state='sending' AND lease_owner=? AND lease_until>? AND routing_epoch=(SELECT routing_epoch FROM notification_channels WHERE id=channel_id) AND (kind<>'channel.test' OR revision=(SELECT revision FROM notification_channels WHERE id=channel_id))`, state, next, out.HTTP, out.Code, sent, finished, d.id, d.owner, now.Unix())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE notification_delivery_attempts SET finished_at=?,http_status=NULLIF(?,0),error_code=?,provider_message_id=? WHERE delivery_id=? AND attempt_no=? AND finished_at IS NULL`, now.Unix(), out.HTTP, out.Code, out.ProviderID, d.id, d.attempt); err != nil {
			return err
		}
		if state == "failed" {
			if _, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='canceled',finished_at=?,last_error_code='dependency_failed' WHERE depends_on=? AND state IN ('pending','retry_wait')`, now.Unix(), d.id); err != nil {
				return err
			}
		}
		if out.Code == "rate_limited" || out.RetryAfter > 0 {
			until := nextAttempt(now, d.cycle, out.RetryAfter)
			_, err = tx.ExecContext(ctx, `UPDATE notification_rate_limits SET cooldown_until=MAX(cooldown_until,?) WHERE rate_key=?`, until, d.channel.rateKey)
		}
		return err
	})
}

func (w Worker) deliver(ctx context.Context, d deliveryClaim) error {
	started := w.Now()
	c, err := w.channel(ctx, w.DB, d.channel.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err != nil || c.epoch != d.channel.epoch || (d.revision != nil && *d.revision != c.Revision) || (d.revision == nil && !c.Enabled) {
		return nil
	}
	var valid bool
	if err = w.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries WHERE id=? AND state='sending' AND lease_owner=? AND lease_until>?)`, d.id, d.owner, w.Now().Unix()).Scan(&valid); err != nil || !valid {
		return err
	}
	out := Outcome{}
	route, err := w.ProxyRoute(ctx, c.ProxyID)
	if err != nil {
		out = Outcome{Code: "proxy_unavailable", Retry: true}
	} else {
		defer route.Close()
		transport := w.Transport
		if route.Transport != nil {
			transport = route.Transport
		}
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out = send(requestCtx, c.Kind, c.destination, d.payload, w.Now(), transport)
		cancel()
	}
	// Preserve the attempt result even if shutdown canceled the network request.
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = w.finish(commitCtx, d, out)
	if w.Logger != nil {
		if out.Code != "" {
			w.Logger.WarnContext(ctx, "notification delivery failed", "channel_id", c.ID, "delivery_id", d.id, "http_status", out.HTTP, "error_code", out.Code, "elapsed_ms", w.Now().Sub(started).Milliseconds())
		} else {
			w.Logger.InfoContext(ctx, "notification delivered", "channel_id", c.ID, "delivery_id", d.id, "http_status", out.HTTP)
		}
	}
	return err
}

// Run performs four independent sends at most. Each claim has a database lease,
// so another process can safely run the same loop against the same database.
func (w Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for ctx.Err() == nil {
				d, err := w.claim(ctx)
				if err == nil && d.id != "" {
					err = w.deliver(ctx, d)
				}
				if err != nil {
					w.logError(ctx, err)
				}
				if err == nil && d.id != "" {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	defer wg.Wait()
	for ctx.Err() == nil {
		if err := w.Materialize(ctx); err != nil {
			w.logError(ctx, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (w Worker) logError(ctx context.Context, err error) {
	if w.Logger != nil && ctx.Err() == nil {
		w.Logger.ErrorContext(ctx, "notification worker failed", diagnostics.Error(err))
	}
}

type Delivery struct {
	ID          string            `json:"id"`
	ChannelID   string            `json:"channel_id"`
	ChannelName string            `json:"channel_name"`
	Kind        string            `json:"kind"`
	BatchID     *string           `json:"batch_id"`
	RunID       *int64            `json:"run_id"`
	State       string            `json:"state"`
	Attempts    int               `json:"attempts"`
	NextAttempt int64             `json:"next_attempt_at"`
	HTTP        *int              `json:"http_status"`
	Error       string            `json:"error_code"`
	Created     int64             `json:"created_at"`
	Sent        *int64            `json:"sent_at"`
	Retryable   bool              `json:"can_retry"`
	Payload     json.RawMessage   `json:"payload,omitempty"`
	History     []DeliveryAttempt `json:"history,omitempty"`
}
type DeliveryAttempt struct {
	Number     int    `json:"attempt_no"`
	Started    int64  `json:"started_at"`
	Finished   *int64 `json:"finished_at"`
	HTTP       *int   `json:"http_status"`
	Error      string `json:"error_code"`
	ProviderID string `json:"provider_message_id,omitempty"`
}
