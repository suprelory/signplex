// Package notification persists subscriptions and delivers check-in results independently of check-ins.
package notification

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"signplex/internal/secret"
	"signplex/internal/service"
	"signplex/internal/store"
)

var ErrChanged = errors.New("通知配置已更改，请刷新后重试")
var ErrRetry = errors.New("此消息当前不能重投，可能已在发送、正文已清理或接收端已更改")
var ErrDeliveryActive = errors.New("投递仍在处理，完成后才能删除")

type Manager struct{ service.Config }

type Filters struct {
	SiteScope   string   `json:"site_scope"`
	SiteIDs     []string `json:"site_ids"`
	Triggers    []string `json:"triggers"`
	Events      []string `json:"events"`
	HideAccount bool     `json:"hide_account"`
}

type Destination struct {
	URL       string `json:"url,omitempty"`
	BotToken  string `json:"bot_token,omitempty"`
	ChatID    string `json:"chat_id,omitempty"`
	ThreadID  int64  `json:"message_thread_id,omitempty"`
	Bearer    string `json:"bearer,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Keyword   string `json:"keyword,omitempty"`
	AllowHTTP bool   `json:"allow_http"`
}

type DestinationEdit struct {
	URL       *string `json:"url"`
	BotToken  *string `json:"bot_token"`
	ChatID    *string `json:"chat_id"`
	ThreadID  *int64  `json:"message_thread_id"`
	Bearer    *string `json:"bearer"`
	Secret    *string `json:"secret"`
	Keyword   *string `json:"keyword"`
	AllowHTTP *bool   `json:"allow_http"`
}

type ChannelInput struct {
	Kind        *string          `json:"kind"`
	Name        *string          `json:"name"`
	Enabled     *bool            `json:"enabled"`
	Revision    *int             `json:"revision"`
	ProxyID     *string          `json:"proxy_id"`
	SiteScope   *string          `json:"site_scope"`
	SiteIDs     *[]string        `json:"site_ids"`
	Triggers    *[]string        `json:"triggers"`
	Events      *[]string        `json:"events"`
	HideAccount *bool            `json:"hide_account"`
	Destination *DestinationEdit `json:"destination"`
}

type Channel struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Revision int    `json:"revision"`
	ProxyID  string `json:"proxy_id"`
	Filters
	Target      string `json:"target_summary"`
	HasURL      bool   `json:"has_url"`
	HasBotToken bool   `json:"has_bot_token"`
	HasChatID   bool   `json:"has_chat_id"`
	HasBearer   bool   `json:"has_bearer"`
	HasSecret   bool   `json:"has_secret"`
	ThreadID    int64  `json:"message_thread_id"`
	Keyword     string `json:"keyword"`
	AllowHTTP   bool   `json:"allow_http"`
	LastSuccess *int64 `json:"last_success_at"`
	LastError   string `json:"last_error_code"`
	epoch       int
	rateKey     string
	destination Destination
}

const channelSelect = `SELECT c.id,c.kind,c.name,c.enabled,c.revision,c.routing_epoch,COALESCE(c.proxy_id,''),c.filters_json,c.config_box,c.rate_key,
 (SELECT MAX(sent_at) FROM notification_deliveries WHERE channel_id=c.id AND history_deleted_at IS NULL),
 COALESCE((SELECT last_error_code FROM notification_deliveries WHERE channel_id=c.id AND history_deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT 1),'')
 FROM notification_channels c`

func (m Manager) readChannel(row interface{ Scan(...any) error }) (c Channel, err error) {
	var filters string
	var box []byte
	err = row.Scan(&c.ID, &c.Kind, &c.Name, &c.Enabled, &c.Revision, &c.epoch, &c.ProxyID, &filters, &box, &c.rateKey, &c.LastSuccess, &c.LastError)
	if err != nil {
		return
	}
	if err = json.Unmarshal([]byte(filters), &c.Filters); err != nil {
		return
	}
	var raw string
	raw, err = m.Vault.Token("notification/"+c.Kind, c.ID, box)
	if err != nil {
		return
	}
	err = json.Unmarshal([]byte(raw), &c.destination)
	if err != nil {
		return
	}
	d := c.destination
	c.HasURL, c.HasBotToken, c.HasChatID, c.HasBearer, c.HasSecret = d.URL != "", d.BotToken != "", d.ChatID != "", d.Bearer != "", d.Secret != ""
	c.ThreadID, c.Keyword, c.AllowHTTP = d.ThreadID, d.Keyword, d.AllowHTTP
	c.Target = "Telegram · 已配置接收端"
	if d.URL != "" {
		u, _ := url.Parse(d.URL)
		c.Target = u.Hostname() + " · 已配置接收端"
	}
	return
}

func (m Manager) channel(ctx context.Context, q store.Queryer, id string) (Channel, error) {
	return m.readChannel(q.QueryRowContext(ctx, channelSelect+" WHERE c.id=? AND c.deleted_at IS NULL", id))
}

func (m Manager) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := m.Reader().QueryContext(ctx, channelSelect+" WHERE c.deleted_at IS NULL ORDER BY c.created_at,c.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		c, e := m.readChannel(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m Manager) SaveChannel(ctx context.Context, id string, input ChannelInput) (result Channel, err error) {
	err = m.Write(ctx, func(tx *sql.Tx) error {
		c := Channel{ID: id, Revision: 1, epoch: 1, Filters: Filters{SiteScope: "all", SiteIDs: []string{}, Triggers: []string{"manual", "scheduled"}, Events: []string{"batch.summary", "run.alert"}}}
		var previous Channel
		if id != "" {
			var e error
			c, e = m.channel(ctx, tx, id)
			if e != nil {
				return e
			}
			if input.Revision == nil || *input.Revision != c.Revision {
				return ErrChanged
			}
			previous = c
			c.Revision++
		} else {
			c.ID = secret.ID()
		}
		if input.Kind != nil {
			if id != "" && *input.Kind != c.Kind {
				return service.InvalidInput("渠道类型不能修改，请新建渠道")
			}
			c.Kind = *input.Kind
		}
		if input.Name != nil {
			c.Name = strings.TrimSpace(*input.Name)
		}
		if c.Name == "" || utf8.RuneCountInString(c.Name) > 100 {
			return service.InvalidInput("渠道名称须为 1 至 100 个字符")
		}
		if input.Enabled != nil {
			c.Enabled = *input.Enabled
		}
		if input.ProxyID != nil {
			c.ProxyID = *input.ProxyID
		}
		if input.SiteScope != nil {
			c.SiteScope = *input.SiteScope
		}
		if input.SiteIDs != nil {
			c.SiteIDs = slices.Clone(*input.SiteIDs)
		}
		if input.Triggers != nil {
			c.Triggers = slices.Clone(*input.Triggers)
		}
		if input.Events != nil {
			c.Events = slices.Clone(*input.Events)
		}
		if input.HideAccount != nil {
			c.HideAccount = *input.HideAccount
		}
		if e := validateFilters(ctx, tx, &c.Filters); e != nil {
			return e
		}
		if d := input.Destination; d != nil {
			for _, v := range []struct {
				dst *string
				src *string
			}{{&c.destination.URL, d.URL}, {&c.destination.BotToken, d.BotToken}, {&c.destination.ChatID, d.ChatID}, {&c.destination.Bearer, d.Bearer}, {&c.destination.Secret, d.Secret}, {&c.destination.Keyword, d.Keyword}} {
				if v.src != nil {
					*v.dst = strings.TrimSpace(*v.src)
				}
			}
			if d.ThreadID != nil {
				c.destination.ThreadID = *d.ThreadID
			}
			if d.AllowHTTP != nil {
				c.destination.AllowHTTP = *d.AllowHTTP
			}
		}
		if e := validateDestination(c.Kind, &c.destination); e != nil {
			return e
		}
		if id != "" && (c.Enabled != previous.Enabled || !reflect.DeepEqual(c.Filters, previous.Filters) || targetIdentity(c.Kind, c.destination) != targetIdentity(previous.Kind, previous.destination)) {
			c.epoch++
		}
		c.rateKey = hex.EncodeToString(m.Vault.Fingerprint("notification-rate", rateIdentity(c.Kind, c.destination)))
		raw, _ := json.Marshal(c.destination)
		filters, _ := json.Marshal(c.Filters)
		box := m.Vault.Seal("notification/"+c.Kind, c.ID, string(raw))
		if id == "" {
			_, e := tx.ExecContext(ctx, `INSERT INTO notification_channels(id,kind,name,enabled,proxy_id,filters_json,config_box,rate_key,created_at) VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?)`, c.ID, c.Kind, c.Name, c.Enabled, c.ProxyID, string(filters), box, c.rateKey, m.Now().Unix())
			if e != nil {
				return e
			}
		} else {
			_, e := tx.ExecContext(ctx, `UPDATE notification_channels SET name=?,enabled=?,revision=?,routing_epoch=?,proxy_id=NULLIF(?,''),filters_json=?,config_box=?,rate_key=? WHERE id=?`, c.Name, c.Enabled, c.Revision, c.epoch, c.ProxyID, string(filters), box, c.rateKey, c.ID)
			if e != nil {
				return e
			}
			if e = cancelStale(ctx, tx, c, m.Now().Unix()); e != nil {
				return e
			}
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO notification_rate_limits(rate_key) VALUES(?) ON CONFLICT DO NOTHING`, c.rateKey)
		if e != nil {
			return e
		}
		result, e = m.channel(ctx, tx, c.ID)
		return e
	})
	return
}

func cancelStale(ctx context.Context, tx *sql.Tx, c Channel, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='canceled',finished_at=?,last_error_code='configuration_changed',lease_owner=NULL,lease_until=NULL
 WHERE channel_id=? AND state IN ('pending','retry_wait','sending','failed') AND (routing_epoch<>? OR (kind='channel.test' AND revision<>?))`, now, c.ID, c.epoch, c.Revision)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE notification_delivery_attempts SET finished_at=?,error_code='configuration_changed' WHERE finished_at IS NULL AND delivery_id IN (SELECT id FROM notification_deliveries WHERE channel_id=? AND state='canceled')`, now, c.ID)
	return err
}

func (m Manager) DeleteChannel(ctx context.Context, id string, revision int) error {
	return m.Write(ctx, func(tx *sql.Tx) error {
		c, err := m.channel(ctx, tx, id)
		if err != nil {
			return err
		}
		if revision != c.Revision {
			return ErrChanged
		}
		c.epoch++
		c.Revision++
		if _, err = tx.ExecContext(ctx, `UPDATE notification_channels SET deleted_at=?,enabled=0,revision=?,routing_epoch=?,config_box=NULL,proxy_id=NULL WHERE id=?`, m.Now().Unix(), c.Revision, c.epoch, id); err != nil {
			return err
		}
		return cancelStale(ctx, tx, c, m.Now().Unix())
	})
}

func validateFilters(ctx context.Context, tx *sql.Tx, f *Filters) error {
	if f.SiteScope != "all" && f.SiteScope != "selected" {
		return service.InvalidInput("请选择全部站点或指定站点")
	}
	for _, list := range []*[]string{&f.SiteIDs, &f.Triggers, &f.Events} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
		if *list == nil {
			*list = []string{}
		}
	}
	if len(f.SiteIDs) > 500 {
		return service.InvalidInput("最多选择 500 个站点")
	}
	if f.SiteScope == "all" {
		f.SiteIDs = []string{}
	} else if len(f.SiteIDs) == 0 {
		return service.InvalidInput("请至少选择一个站点")
	}
	for _, id := range f.SiteIDs {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sites WHERE id=?)", id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return service.InvalidInput("所选站点不存在")
		}
	}
	if len(f.Triggers) == 0 || len(f.Events) == 0 {
		return service.InvalidInput("请至少选择一种触发方式和消息类别")
	}
	for _, s := range f.Triggers {
		if s != "manual" && s != "scheduled" {
			return service.InvalidInput("触发方式无效")
		}
	}
	for _, s := range f.Events {
		if s != "batch.summary" && s != "run.alert" && s != "run.recovered" {
			return service.InvalidInput("消息类别无效")
		}
	}
	if slices.Contains(f.Events, "run.recovered") && !slices.Contains(f.Events, "run.alert") {
		return service.InvalidInput("恢复提醒需要同时订阅异常提醒")
	}
	return nil
}

var botPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
var chatPattern = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]+)$`)

func validateDestination(kind string, d *Destination) error {
	for _, s := range []string{d.URL, d.BotToken, d.ChatID, d.Bearer, d.Secret, d.Keyword} {
		if len(s) > 4096 || strings.ContainsAny(s, "\r\n\x00") {
			return service.InvalidInput("通知接收端字段过长或包含控制字符")
		}
	}
	if utf8.RuneCountInString(d.Keyword) > 50 {
		return service.InvalidInput("关键词最多 50 个字符")
	}
	if strings.IndexFunc(d.Bearer, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return service.InvalidInput("Bearer Token 包含无效字符")
	}
	switch kind {
	case "telegram":
		if !botPattern.MatchString(d.BotToken) || !chatPattern.MatchString(d.ChatID) || d.ThreadID < 0 {
			return service.InvalidInput("请填写有效 Bot Token、聊天 ID 和话题 ID")
		}
		if d.URL != "" || d.Bearer != "" || d.Secret != "" || d.Keyword != "" || d.AllowHTTP {
			return service.InvalidInput("Telegram 仅使用 Bot Token、聊天 ID 和话题 ID")
		}
		return nil
	case "webhook", "feishu", "dingtalk", "wecom":
	default:
		return service.InvalidInput("不支持的通知渠道")
	}
	if d.BotToken != "" || d.ChatID != "" || d.ThreadID != 0 {
		return service.InvalidInput("此渠道不使用 Telegram 配置")
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(d.URL, "\\#") {
		return service.InvalidInput("请输入有效的通知 URL")
	}
	if u.Scheme != "https" && !(kind == "webhook" && d.AllowHTTP && u.Scheme == "http") {
		return service.InvalidInput("请使用 HTTPS；内网 Webhook 可显式允许明文 HTTP")
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return service.InvalidInput("通知 URL 端口无效")
		}
	}
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		host := u.Hostname()
		if net.ParseIP(host) != nil && strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		u.Host = host
	}
	if kind != "webhook" {
		if d.Bearer != "" || d.AllowHTTP {
			return service.InvalidInput("群机器人不使用 Bearer 或明文 HTTP")
		}
		if u.Port() != "" && u.Port() != "443" {
			return service.InvalidInput("群机器人必须使用官方 HTTPS 地址")
		}
		switch kind {
		case "feishu":
			if u.Hostname() != "open.feishu.cn" || !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") || strings.TrimPrefix(u.Path, "/open-apis/bot/v2/hook/") == "" || u.RawQuery != "" {
				return service.InvalidInput("请输入飞书官方机器人 Webhook")
			}
		case "dingtalk":
			if u.Hostname() != "oapi.dingtalk.com" || u.Path != "/robot/send" || u.Query().Get("access_token") == "" || len(u.Query()) != 1 {
				return service.InvalidInput("请输入钉钉官方机器人 Webhook（含 access_token）")
			}
		case "wecom":
			if u.Hostname() != "qyapi.weixin.qq.com" || u.Path != "/cgi-bin/webhook/send" || u.Query().Get("key") == "" || len(u.Query()) != 1 {
				return service.InvalidInput("请输入企业微信官方机器人 Webhook（含 key）")
			}
			if d.Secret != "" || d.Keyword != "" {
				return service.InvalidInput("企业微信群机器人不使用签名密钥或关键词")
			}
		}
	} else if d.Keyword != "" {
		return service.InvalidInput("通用 Webhook 不使用文本关键词")
	}
	u.RawQuery = u.Query().Encode()
	d.URL = u.String()
	return nil
}

func targetIdentity(kind string, d Destination) string {
	if kind == "telegram" {
		return kind + "\x00" + d.BotToken + "\x00" + d.ChatID + "\x00" + strconv.FormatInt(d.ThreadID, 10)
	}
	return kind + "\x00" + d.URL
}
func rateIdentity(kind string, d Destination) string {
	if kind == "telegram" {
		return kind + "\x00" + d.BotToken + "\x00" + d.ChatID
	}
	return targetIdentity(kind, d)
}
func (f Filters) matches(site, trigger string) bool {
	return slices.Contains(f.Triggers, trigger) && (f.SiteScope == "all" || slices.Contains(f.SiteIDs, site))
}
