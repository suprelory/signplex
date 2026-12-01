package notification

import (
	"context"
	"database/sql"
	"strings"

	"signplex/internal/service"
)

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
	if f.Limit < 1 || f.Limit > 100 || f.Offset < 0 || f.Offset > 1000000 || f.RunID < 0 {
		return page, service.InvalidInput("分页或任务编号无效")
	}
	clauses := []string{"1=1"}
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
	tx, e := m.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return page, e
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_deliveries d`+where, args...).Scan(&page.Total); err != nil {
		return
	}
	readArgs := append([]any{m.Now().Unix() - 30*24*3600}, args...)
	readArgs = append(readArgs, f.Limit, f.Offset)
	rows, e := tx.QueryContext(ctx, deliverySelect+where+" ORDER BY d.created_at DESC,d.id DESC LIMIT ? OFFSET ?", readArgs...)
	if e != nil {
		return page, e
	}
	for rows.Next() {
		d, e := scanDelivery(rows)
		if e != nil {
			rows.Close()
			return page, e
		}
		page.Items = append(page.Items, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	err = tx.Commit()
	page.HasMore = f.Offset+len(page.Items) < page.Total
	return
}

func (m Manager) Delivery(ctx context.Context, id string) (d Delivery, err error) {
	tx, e := m.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return d, e
	}
	defer tx.Rollback()
	d, err = scanDelivery(tx.QueryRowContext(ctx, deliverySelect+" WHERE d.id=?", m.Now().Unix()-30*24*3600, id))
	if err != nil {
		return
	}
	var payload []byte
	if err = tx.QueryRowContext(ctx, "SELECT payload FROM notification_deliveries WHERE id=?", id).Scan(&payload); err != nil {
		return
	}
	d.Payload = payload
	rows, e := tx.QueryContext(ctx, `SELECT attempt_no,started_at,finished_at,http_status,error_code,provider_message_id FROM notification_delivery_attempts WHERE delivery_id=? ORDER BY attempt_no`, id)
	if e != nil {
		return d, e
	}
	for rows.Next() {
		var a DeliveryAttempt
		if err = rows.Scan(&a.Number, &a.Started, &a.Finished, &a.HTTP, &a.Error, &a.ProviderID); err != nil {
			rows.Close()
			return
		}
		d.History = append(d.History, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	err = tx.Commit()
	return
}

func (m Manager) Retry(ctx context.Context, id string) error {
	err := m.Write(ctx, func(tx *sql.Tx) error {
		d, err := scanDelivery(tx.QueryRowContext(ctx, deliverySelect+" WHERE d.id=?", m.Now().Unix()-30*24*3600, id))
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
