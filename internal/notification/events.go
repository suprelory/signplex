package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"signplex/internal/runresult"
	"signplex/internal/secret"
	"signplex/internal/store"
)

type target struct {
	id      string
	epoch   int
	filters Filters
}

// CreateBatch runs in the same transaction that inserted the new runs. Reused runs
// are never passed here, including pre-upgrade history and manual rechecks.
func CreateBatch(ctx context.Context, tx *sql.Tx, ids []int64, trigger string, now int64) (string, error) {
	if len(ids) == 0 {
		return "", nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,routing_epoch,filters_json FROM notification_channels WHERE enabled=1 AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return "", err
	}
	var targets []target
	for rows.Next() {
		var t target
		var raw string
		if err = rows.Scan(&t.id, &t.epoch, &raw); err == nil {
			err = json.Unmarshal([]byte(raw), &t.filters)
		}
		if err != nil {
			rows.Close()
			return "", err
		}
		targets = append(targets, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(targets) == 0 {
		return "", err
	}
	var runs []RunView
	matched := map[string]bool{}
	for _, id := range ids {
		var r RunView
		err = tx.QueryRowContext(ctx, `SELECT r.id,s.id,s.name,a.name,s.kind,r.target_day,r.timezone FROM runs r JOIN accounts a ON a.id=r.account_id JOIN sites s ON s.id=a.site_id WHERE r.id=?`, id).Scan(&r.ID, &r.SiteID, &r.Site, &r.Account, &r.Kind, &r.Day, &r.Timezone)
		if err != nil {
			return "", err
		}
		selected := false
		for _, t := range targets {
			if t.filters.matches(r.SiteID, trigger) {
				matched[t.id] = true
				selected = true
			}
		}
		if selected {
			runs = append(runs, safeRun(r, false))
		}
	}
	if len(runs) == 0 {
		return "", nil
	}
	batch := secret.ID()
	if _, err = tx.ExecContext(ctx, `INSERT INTO notification_batches(id,trigger,created_at,deadline_at) VALUES(?,?,?,?)`, batch, trigger, now, now+900); err != nil {
		return "", err
	}
	for _, r := range runs {
		raw, _ := json.Marshal(r)
		if _, err = tx.ExecContext(ctx, `INSERT INTO notification_batch_members(run_id,batch_id,site_id,display_snapshot) VALUES(?,?,?,?)`, r.ID, batch, r.SiteID, string(raw)); err != nil {
			return "", err
		}
	}
	for _, t := range targets {
		if !matched[t.id] {
			continue
		}
		raw, _ := json.Marshal(t.filters)
		if _, err = tx.ExecContext(ctx, `INSERT INTO notification_batch_targets(batch_id,channel_id,routing_epoch,filters_json) VALUES(?,?,?,?)`, batch, t.id, t.epoch, string(raw)); err != nil {
			return "", err
		}
	}
	return batch, nil
}

func loadTargets(ctx context.Context, q store.Queryer, batch string) ([]target, error) {
	rows, err := q.QueryContext(ctx, `SELECT t.channel_id,t.routing_epoch,t.filters_json FROM notification_batch_targets t JOIN notification_channels c ON c.id=t.channel_id WHERE t.batch_id=? AND c.enabled=1 AND c.deleted_at IS NULL AND c.routing_epoch=t.routing_epoch ORDER BY t.channel_id`, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []target
	for rows.Next() {
		var t target
		var raw string
		if err = rows.Scan(&t.id, &t.epoch, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &t.filters); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func enqueue(ctx context.Context, tx *sql.Tx, t target, key string, msg Message, run *int64, dependency *string, revision *int, now int64) (string, error) {
	msg.EventID = secret.ID()
	raw, err := encodeMessage(msg)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_deliveries(id,channel_id,routing_epoch,revision,event_key,kind,batch_id,run_id,depends_on,payload,next_attempt_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(channel_id,event_key) DO NOTHING`, msg.EventID, t.id, t.epoch, revision, key, msg.Type, msg.BatchID, run, dependency, raw, now, now)
	return msg.EventID, err
}

func (m Manager) TestChannel(ctx context.Context, id string) (delivery string, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error {
		c, e := m.channel(ctx, tx, id)
		if e != nil {
			return e
		}
		now := m.Now().Unix()
		msg := Message{Schema: 1, Type: "channel.test", OccurredAt: time.Unix(now, 0).UTC().Format(time.RFC3339)}
		delivery, e = enqueue(ctx, tx, target{id: c.ID, epoch: c.epoch}, "test/"+secret.ID(), msg, nil, nil, &c.Revision, now)
		return e
	})
	if err == nil {
		m.NotificationWake.Notify()
	}
	return
}

type change struct {
	id, run, at           int64
	state, reason, remote string
	next                  *int64
}

// Materialize consumes changes and closes summaries atomically. No network I/O is
// allowed in this transaction: Store uses a single connection per process.
func (m Manager) Materialize(ctx context.Context) error {
	_, err := m.materializeBatch(ctx)
	return err
}

// After a full page, scan again without waiting for another local wakeup.
// Each page commits separately so other writers can make progress.
func (m Manager) materializeBatch(ctx context.Context) (more bool, err error) {
	const changeLimit, batchLimit = 1000, 100
	err = m.Write(ctx, func(tx *sql.Tx) error {
		now := m.Now().Unix()
		// Recover expired sends once per scan, before generating or claiming work.
		// Reuse the event ID because the receiver may already have accepted it.
		if _, err := tx.ExecContext(ctx, `UPDATE notification_delivery_attempts SET finished_at=?,error_code='response_unknown' WHERE finished_at IS NULL AND delivery_id IN (SELECT id FROM notification_deliveries WHERE state='sending' AND lease_until<=?)`, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=CASE WHEN cycle_attempts>=6 THEN 'failed' ELSE 'retry_wait' END,finished_at=CASE WHEN cycle_attempts>=6 THEN ? END,last_error_code='response_unknown',next_attempt_at=?+CASE cycle_attempts WHEN 1 THEN 30 WHEN 2 THEN 120 WHEN 3 THEN 600 WHEN 4 THEN 3600 ELSE 21600 END,lease_owner=NULL,lease_until=NULL WHERE state='sending' AND lease_until<=?`, now, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='canceled',finished_at=?,last_error_code='dependency_failed' WHERE state IN ('pending','retry_wait') AND depends_on IN (SELECT id FROM notification_deliveries WHERE state IN ('failed','canceled'))`, now); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,run_id,state,reason,remote_day,occurred_at,next_try_at FROM notification_run_changes WHERE processed_at IS NULL ORDER BY id LIMIT ?`, changeLimit)
		if err != nil {
			return err
		}
		var changes []change
		for rows.Next() {
			var c change
			if err = rows.Scan(&c.id, &c.run, &c.state, &c.reason, &c.remote, &c.at, &c.next); err != nil {
				rows.Close()
				return err
			}
			changes = append(changes, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, c := range changes {
			if err = consumeChange(ctx, tx, c, now); err != nil {
				return err
			}
		}
		rows, err = tx.QueryContext(ctx, `SELECT id,trigger FROM notification_batches b WHERE closed_at IS NULL AND (first_pass_at IS NOT NULL OR deadline_at<=?) AND NOT EXISTS(SELECT 1 FROM notification_run_changes c JOIN notification_batch_members m ON m.run_id=c.run_id WHERE m.batch_id=b.id AND c.processed_at IS NULL) AND (deadline_at<=? OR NOT EXISTS(SELECT 1 FROM notification_batch_members m JOIN runs r ON r.id=m.run_id WHERE m.batch_id=b.id AND (r.lease_id IS NOT NULL OR r.state IN ('pending','checking','submitting','verifying') OR (r.state='failed' AND r.next_try_at IS NOT NULL)))) ORDER BY created_at LIMIT ?`, now, now, batchLimit)
		if err != nil {
			return err
		}
		type batch struct{ id, trigger string }
		var batches []batch
		for rows.Next() {
			var b batch
			if err = rows.Scan(&b.id, &b.trigger); err != nil {
				rows.Close()
				return err
			}
			batches = append(batches, b)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, b := range batches {
			targets, e := loadTargets(ctx, tx, b.id)
			if e != nil {
				return e
			}
			runs, e := batchRuns(ctx, tx, b.id)
			if e != nil {
				return e
			}
			for _, t := range targets {
				if !slices.Contains(t.filters.Events, "batch.summary") {
					continue
				}
				var selected []RunView
				for _, r := range runs {
					if t.filters.matches(r.SiteID, b.trigger) {
						selected = append(selected, r)
					}
				}
				if len(selected) == 0 {
					continue
				}
				if _, e = enqueue(ctx, tx, t, "summary/"+b.id, summaryMessage(b.id, b.trigger, now, selected, t.filters.HideAccount), nil, nil, nil, now); e != nil {
					return e
				}
			}
			if _, e = tx.ExecContext(ctx, `UPDATE notification_batches SET closed_at=? WHERE id=?`, now, b.id); e != nil {
				return e
			}
		}
		more = len(changes) == changeLimit || len(batches) == batchLimit
		return nil
	})
	return more && err == nil, err
}

// prune expires message bodies and attempts while retaining deduplication state.
func (m Manager) prune(ctx context.Context) error {
	return m.Write(ctx, func(tx *sql.Tx) error {
		cutoff := m.Now().Unix() - 30*24*3600
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_delivery_attempts WHERE delivery_id IN (SELECT id FROM notification_deliveries WHERE state IN ('sent','failed','canceled') AND finished_at<?)`, cutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET payload=NULL WHERE payload IS NOT NULL AND state IN ('sent','failed','canceled') AND finished_at<?`, cutoff); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM notification_run_changes WHERE processed_at IS NOT NULL AND processed_at<?`, cutoff)
		return err
	})
}

func consumeChange(ctx context.Context, tx *sql.Tx, c change, now int64) error {
	var batch, trigger, raw string
	var episode int
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT m.batch_id,b.trigger,m.display_snapshot,m.alert_episode,m.alert_open FROM notification_batch_members m JOIN notification_batches b ON b.id=m.batch_id WHERE m.run_id=?`, c.run).Scan(&batch, &trigger, &raw, &episode, &open)
	if err != nil {
		return err
	}
	var r RunView
	if err = json.Unmarshal([]byte(raw), &r); err != nil {
		return err
	}
	r.State, r.Reason, r.RemoteDay = c.state, c.reason, c.remote
	r.NextTry = c.next
	complete := runresult.Complete(r.State)
	paused := (r.State == "unknown" || r.State == "needs_action" || r.State == "failed") && r.Reason == "paused"
	abnormal := !complete && !paused && !r.retrying() && (r.State == "unknown" || r.State == "needs_action" || r.State == "failed" || r.State == "expired" || (r.Kind == "new-api" && r.RemoteDay != "" && r.RemoteDay != r.Day))
	event := ""
	if abnormal && !open {
		open = true
		episode++
		event = "run.alert"
	} else if complete && open {
		open = false
		event = "run.recovered"
	}
	if event == "run.recovered" {
		// The display snapshot predates execution. Load the committed reward only
		// while the run still matches this recovery; later corrections invalidate it.
		err = tx.QueryRowContext(ctx, `SELECT reward_value,COALESCE(reward_source,'') FROM runs WHERE id=? AND state=? AND COALESCE(remote_day,'')=?`, r.ID, r.State, r.RemoteDay).Scan(&r.RewardValue, &r.RewardSource)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	if event != "" {
		targets, e := loadTargets(ctx, tx, batch)
		if e != nil {
			return e
		}
		for _, t := range targets {
			if !t.filters.matches(r.SiteID, trigger) || !slices.Contains(t.filters.Events, event) {
				continue
			}
			episodeKey := strconv.FormatInt(r.ID, 10) + "/" + strconv.Itoa(episode)
			key := "alert/" + episodeKey
			var dependency *string
			if event == "run.recovered" {
				key = "recovered/" + episodeKey
				var id, state string
				e = tx.QueryRowContext(ctx, `SELECT id,state FROM notification_deliveries WHERE channel_id=? AND event_key=?`, t.id, "alert/"+episodeKey).Scan(&id, &state)
				if e == sql.ErrNoRows {
					continue
				}
				if e != nil {
					return e
				}
				if state == "failed" || state == "canceled" {
					continue
				}
				dependency = &id
			}
			view := safeRun(r, t.filters.HideAccount)
			msg := Message{Schema: 1, Type: event, OccurredAt: time.Unix(c.at, 0).UTC().Format(time.RFC3339), BatchID: &batch, Trigger: trigger, Run: &view}
			if _, e = enqueue(ctx, tx, t, key, msg, &r.ID, dependency, nil, now); e != nil {
				return e
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE notification_batch_members SET alert_episode=?,alert_open=?,last_change_id=?,signed_in_batch=MAX(signed_in_batch,?) WHERE run_id=?`, episode, open, c.id, r.State == "signed", r.ID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE notification_run_changes SET processed_at=? WHERE id=?`, now, c.id)
	return err
}

func batchRuns(ctx context.Context, tx *sql.Tx, batch string) ([]RunView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.display_snapshot,r.state,COALESCE(r.reason,''),COALESCE(r.remote_day,''),r.reward_quota,r.reward_value,COALESCE(r.reward_source,''),m.signed_in_batch,r.next_try_at FROM notification_batch_members m JOIN runs r ON r.id=m.run_id WHERE m.batch_id=? ORDER BY r.id`, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []RunView
	for rows.Next() {
		var r RunView
		var raw, state, reason, remote, source string
		var quota *int64
		var value *string
		var newly bool
		var next *int64
		if err = rows.Scan(&raw, &state, &reason, &remote, &quota, &value, &source, &newly, &next); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		r.State, r.Reason, r.RemoteDay, r.RewardValue, r.RewardSource, r.quota, r.newly = state, reason, remote, value, source, quota, newly
		r.NextTry = next
		if r.Kind == "new-api" && runresult.Complete(r.State) && r.quota != nil && r.RewardValue == nil {
			r.RewardValue = new(strconv.FormatInt(*r.quota, 10))
			r.RewardSource = "quota"
			if *r.quota == 0 {
				r.RewardSource = "quota_usd"
			}
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}
