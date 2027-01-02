package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"signplex/internal/service"
)

const maxDeliveryPageSize = 100

type DeliveryFilter struct {
	ChannelID, BatchID, State string
	RunID                     int64
	Limit, Offset             int
}
type DeliveryPage struct {
	Items   []Delivery `json:"items"`
	Total   int        `json:"total"`
	HasMore bool       `json:"has_more"`
}

const retryableSQL = `d.state='failed' AND d.payload IS NOT NULL AND d.finished_at>=? AND c.deleted_at IS NULL AND d.routing_epoch=c.routing_epoch AND ((d.kind='channel.test' AND d.revision=c.revision) OR (d.kind<>'channel.test' AND c.enabled=1)) AND (d.depends_on IS NULL OR EXISTS(SELECT 1 FROM notification_deliveries p WHERE p.id=d.depends_on AND p.state='sent'))`
const deliverySelect = `SELECT d.id,d.channel_id,c.name,d.kind,d.batch_id,d.run_id,d.state,d.attempts,d.next_attempt_at,d.last_http,d.last_error_code,d.created_at,d.sent_at,(` + retryableSQL + `) FROM notification_deliveries d JOIN notification_channels c ON c.id=d.channel_id`

func scanDelivery(row interface{ Scan(...any) error }) (d Delivery, err error) {
	err = row.Scan(&d.ID, &d.ChannelID, &d.ChannelName, &d.Kind, &d.BatchID, &d.RunID, &d.State, &d.Attempts, &d.NextAttempt, &d.HTTP, &d.Error, &d.Created, &d.Sent, &d.Retryable)
	return
}

func (m Manager) Deliveries(ctx context.Context, f DeliveryFilter) (page DeliveryPage, err error) {
	page.Items = []Delivery{}
	if f.Limit < 1 || f.Limit > maxDeliveryPageSize || f.Offset < 0 || f.Offset > 1000000 || f.RunID < 0 {
		return page, service.InvalidInput("分页或任务编号无效")
	}
	clauses := []string{"d.history_deleted_at IS NULL"}
	args := []any{}
	for _, p := range []struct{ column, value string }{{"d.channel_id", f.ChannelID}, {"d.batch_id", f.BatchID}, {"d.state", f.State}} {
		if p.value != "" {
			clauses = append(clauses, p.column+"=?")
			args = append(args, p.value)
		}
	}
	if f.State != "" {
		switch f.State {
		case "pending", "sending", "sent", "retry_wait", "failed", "canceled":
		default:
			return page, service.InvalidInput("投递状态无效")
		}
	}
	if f.RunID != 0 {
		clauses = append(clauses, "d.run_id=?")
		args = append(args, f.RunID)
	}
	where := " WHERE " + strings.Join(clauses, " AND ")
	err = m.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_deliveries d`+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		readArgs := append([]any{m.Now().Unix() - 30*24*3600}, args...)
		readArgs = append(readArgs, f.Limit, f.Offset)
		rows, err := tx.QueryContext(ctx, deliverySelect+where+" ORDER BY d.created_at DESC,d.id DESC LIMIT ? OFFSET ?", readArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDelivery(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return
	}
	page.HasMore = f.Offset+len(page.Items) < page.Total
	return
}

func (m Manager) Delivery(ctx context.Context, id string) (d Delivery, err error) {
	err = m.Read(ctx, func(tx *sql.Tx) error {
		var err error
		d, err = scanDelivery(tx.QueryRowContext(ctx, deliverySelect+" WHERE d.id=? AND d.history_deleted_at IS NULL", m.Now().Unix()-30*24*3600, id))
		if err != nil {
			return err
		}
		var payload []byte
		if err = tx.QueryRowContext(ctx, "SELECT payload FROM notification_deliveries WHERE id=?", id).Scan(&payload); err != nil {
			return err
		}
		d.Payload = payload
		rows, err := tx.QueryContext(ctx, `SELECT attempt_no,started_at,finished_at,http_status,error_code,provider_message_id FROM notification_delivery_attempts WHERE delivery_id=? ORDER BY attempt_no`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a DeliveryAttempt
			if err = rows.Scan(&a.Number, &a.Started, &a.Finished, &a.HTTP, &a.Error, &a.ProviderID); err != nil {
				return err
			}
			d.History = append(d.History, a)
		}
		return rows.Err()
	})
	return
}

func (m Manager) Retry(ctx context.Context, id string) error {
	err := m.Write(ctx, func(tx *sql.Tx) error {
		d, err := scanDelivery(tx.QueryRowContext(ctx, deliverySelect+" WHERE d.id=? AND d.history_deleted_at IS NULL", m.Now().Unix()-30*24*3600, id))
		if err != nil {
			return err
		}
		if !d.Retryable {
			return ErrRetry
		}
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='pending',cycle_attempts=0,next_attempt_at=?,finished_at=NULL WHERE id=? AND state='failed'`, m.Now().Unix(), id)
		return err
	})
	if err == nil {
		m.NotificationWake.Notify()
	}
	return err
}

func (m Manager) DeleteDelivery(ctx context.Context, id string) error {
	return m.DeleteDeliveries(ctx, []string{id})
}

func (m Manager) DeleteDeliveries(ctx context.Context, ids []string) error {
	if len(ids) == 0 || len(ids) > maxDeliveryPageSize {
		return service.InvalidInput("每次请选择 1 至 100 条投递记录")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || seen[id] {
			return service.InvalidInput("投递记录编号不能为空或重复")
		}
		seen[id] = true
	}
	raw, _ := json.Marshal(ids)
	keys := string(raw)
	return m.Write(ctx, func(tx *sql.Tx) error {
		// Check the entire selection under the write lock, including any concurrent retries.
		var found, removable int
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE state IN ('sent','failed','canceled'))
			FROM notification_deliveries WHERE history_deleted_at IS NULL AND id IN (SELECT value FROM json_each(?))`, keys).Scan(&found, &removable)
		if err != nil {
			return err
		}
		if found != len(ids) {
			return sql.ErrNoRows
		}
		if removable != found {
			return ErrDeliveryActive
		}
		_, err = deleteDeliveryHistory(ctx, tx, keys, m.Now().Unix())
		return err
	})
}

// CleanupDeliveryHistory removes one batch of completed deliveries from history.
// The caller holds the write transaction so a retry cannot race the selection.
func CleanupDeliveryHistory(ctx context.Context, tx *sql.Tx, before, now int64, limit int) (int64, error) {
	var keys string
	err := tx.QueryRowContext(ctx, `SELECT json_group_array(id) FROM (
		SELECT id FROM notification_deliveries
		WHERE history_deleted_at IS NULL AND state IN ('sent','failed','canceled')
		  AND COALESCE(finished_at,sent_at,created_at) < ?
		LIMIT ?
	)`, before, limit).Scan(&keys)
	if err != nil || keys == "[]" {
		return 0, err
	}
	return deleteDeliveryHistory(ctx, tx, keys, now)
}

func deleteDeliveryHistory(ctx context.Context, tx *sql.Tx, keys string, now int64) (int64, error) {
	if _, err := tx.ExecContext(ctx, "DELETE FROM notification_delivery_attempts WHERE delivery_id IN (SELECT value FROM json_each(?))", keys); err != nil {
		return 0, err
	}
	// Keep the event key and state for deduplication and recovery notifications.
	result, err := tx.ExecContext(ctx, "UPDATE notification_deliveries SET history_deleted_at=?,payload=NULL WHERE id IN (SELECT value FROM json_each(?))", now, keys)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
