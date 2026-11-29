package notification

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"signplex/internal/runresult"
)

type RunView struct {
	ID           int64   `json:"id"`
	SiteID       string  `json:"site_id"`
	Site         string  `json:"site"`
	Account      string  `json:"account"`
	Kind         string  `json:"site_kind"`
	Day          string  `json:"target_day"`
	RemoteDay    string  `json:"remote_day,omitempty"`
	Timezone     string  `json:"timezone"`
	State        string  `json:"state"`
	Reason       string  `json:"reason,omitempty"`
	RewardValue  *string `json:"reward_value,omitempty"`
	RewardSource string  `json:"reward_source,omitempty"`
	quota        *int64
	newly        bool
}

type Counts struct {
	Total         int `json:"total"`
	Signed        int `json:"signed"`
	AlreadySigned int `json:"already_signed"`
	Confirmed     int `json:"confirmed"`
	Failed        int `json:"failed"`
	NeedsAction   int `json:"needs_action"`
	Unknown       int `json:"unknown"`
	Expired       int `json:"expired"`
	Paused        int `json:"paused"`
	Pending       int `json:"pending"`
}

func (c *Counts) add(r RunView) {
	c.Total++
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action") {
		c.Paused++
		return
	}
	switch r.State {
	case "signed":
		c.Signed++
	case "already_signed":
		c.AlreadySigned++
	case "confirmed":
		c.Confirmed++
	case "failed":
		c.Failed++
	case "needs_action":
		c.NeedsAction++
	case "unknown":
		c.Unknown++
	case "expired":
		c.Expired++
	default:
		c.Pending++
	}
}

type SiteGroup struct {
	SiteID       string    `json:"site_id"`
	Name         string    `json:"site"`
	Day          string    `json:"target_day"`
	Timezone     string    `json:"timezone"`
	Counts       Counts    `json:"counts"`
	NewRewardUSD *string   `json:"new_reward_usd"`
	Runs         []RunView `json:"runs"`
}
type Message struct {
	Schema       int         `json:"schema_version"`
	EventID      string      `json:"event_id"`
	Type         string      `json:"type"`
	OccurredAt   string      `json:"occurred_at"`
	BatchID      *string     `json:"batch_id"`
	Trigger      string      `json:"trigger,omitempty"`
	Counts       *Counts     `json:"counts,omitempty"`
	NewRewardUSD *string     `json:"new_reward_usd"`
	Sites        []SiteGroup `json:"sites,omitempty"`
	Run          *RunView    `json:"run,omitempty"`
	Truncated    bool        `json:"truncated"`
	OmittedCount int         `json:"omitted_count"`
}

func safeText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	chars := []rune(s)
	if len(chars) > max {
		return string(chars[:max]) + "…"
	}
	return s
}

var decimal = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)

func safeRun(r RunView, hide bool) RunView {
	r.Site = safeText(r.Site, 100)
	r.Account = safeText(r.Account, 100)
	if hide {
		r.Account = "#" + strconv.FormatInt(r.ID, 10)
	}
	r.Reason = safeReason(r.Reason)
	if _, err := time.Parse(time.DateOnly, r.RemoteDay); err != nil {
		r.RemoteDay = ""
	}
	if r.RewardValue != nil && (len(*r.RewardValue) > 128 || !decimal.MatchString(*r.RewardValue)) {
		r.RewardValue = nil
	}
	switch r.RewardSource {
	case "quota_usd", "custom_usd", "custom_raw", "quota", "current_rate_usd", "balance_estimate_usd", "status", "receipt":
	default:
		r.RewardValue = nil
		r.RewardSource = ""
	}
	if !runresult.Complete(r.State) {
		r.RewardValue = nil
		r.RewardSource = ""
	}
	return r
}

var reasons = map[string]string{
	"date_mismatch": "原站回执日期与目标日期不一致", "no_record": "原站尚无目标日记录", "paused": "已暂停",
	"network": "网络连接失败", "proxy_unavailable": "代理不可用", "proxy_auth": "代理认证失败", "timeout": "请求超时",
	"unauthorized": "凭据无效", "forbidden": "访问被拒绝", "rate_limited": "请求受到限流", "server_error": "原站服务异常",
	"interaction_required": "需要到原站完成交互验证", "identity_changed": "账号身份变化，请核对凭据", "credential_changed": "凭据已变更，请核对原站结果",
	"expired": "任务已过期", "day_expired": "已超过目标业务日", "verification_interrupted": "验证过程被中断",
	"verification_failed": "验证未通过", "verification_unavailable": "验证平台不可用", "verification_timeout": "验证超时",
	"invalid_response": "原站响应无法识别", "custom_response_conflict": "响应条件冲突", "password_rejected": "登录凭据被拒绝",
	"session_expired": "会话已失效", "login_receipt": "登录回执已确认", "config_changed": "站点配置已变更",
	"remote_user_id_required": "需要填写站点用户 ID", "anyrouter_cookie_required": "需要更新 Cookie", "token_rejected": "访问令牌被拒绝",
}

func safeReason(s string) string {
	if s == "" {
		return ""
	}
	if _, ok := reasons[s]; ok {
		return s
	}
	return "other"
}
func reasonText(s string) string {
	if v, ok := reasons[s]; ok {
		return v
	}
	return "请在面板执行记录中查看结果"
}

func summaryMessage(batch, trigger string, now int64, runs []RunView, hide bool) Message {
	msg := Message{Schema: 1, Type: "batch.summary", OccurredAt: time.Unix(now, 0).UTC().Format(time.RFC3339), BatchID: &batch, Trigger: trigger, Counts: &Counts{}}
	totals := runresult.RewardSummary{}
	groups := map[string]*SiteGroup{}
	rewards := map[string]*runresult.RewardSummary{}
	for _, raw := range runs {
		r := safeRun(raw, hide)
		msg.Counts.add(r)
		totals.Add(r.Kind, r.State, r.newly, r.quota, r.RewardValue, r.RewardSource)
		key := r.SiteID + "/" + r.Day + "/" + r.Timezone
		if groups[key] == nil {
			groups[key] = &SiteGroup{SiteID: r.SiteID, Name: r.Site, Day: r.Day, Timezone: r.Timezone, Runs: []RunView{}}
			rewards[key] = &runresult.RewardSummary{}
		}
		g := groups[key]
		g.Counts.add(r)
		g.Runs = append(g.Runs, r)
		rewards[key].Add(r.Kind, r.State, r.newly, r.quota, r.RewardValue, r.RewardSource)
	}
	msg.NewRewardUSD = totals.NewRewardUSD
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		groups[k].NewRewardUSD = rewards[k].NewRewardUSD
		msg.Sites = append(msg.Sites, *groups[k])
	}
	return msg
}

// Bound the serialized, immutable webhook body. Counts retain every subscribed member.
func encodeMessage(msg Message) ([]byte, error) {
	for {
		raw, err := json.Marshal(msg)
		if err != nil || len(raw) <= 64<<10 {
			return raw, err
		}
		msg.Truncated = true
		if len(msg.Sites) == 0 {
			return nil, fmt.Errorf("notification payload exceeds size limit")
		}
		g := &msg.Sites[len(msg.Sites)-1]
		if len(g.Runs) > 0 {
			g.Runs = g.Runs[:len(g.Runs)-1]
			msg.OmittedCount++
		} else {
			msg.Sites = msg.Sites[:len(msg.Sites)-1]
		}
	}
}

func countText(c Counts) string {
	return fmt.Sprintf("%d 个账号 · 新签 %d · 此前已签 %d · 已核实 %d\n失败 %d · 需处理 %d · 待确认 %d · 过期 %d · 已暂停 %d · 待执行/核对 %d", c.Total, c.Signed, c.AlreadySigned, c.Confirmed, c.Failed, c.NeedsAction, c.Unknown, c.Expired, c.Paused, c.Pending)
}
func money(value *string) string {
	if value == nil {
		return "金额未知"
	}
	return "$" + *value
}
func renderMessage(msg Message, kind, keyword string) string {
	budget := 3500
	if kind == "wecom" {
		budget = 1800
	}
	title := map[string]string{"batch.summary": "签到汇总", "run.alert": "签到需处理", "run.recovered": "签到已恢复", "channel.test": "通知测试"}[msg.Type]
	prefix := "SignPlex · " + title
	if keyword != "" {
		prefix = safeText(keyword, 50) + "\n" + prefix
	}
	var lines []string
	if msg.Counts != nil {
		prefix += "\n" + countText(*msg.Counts) + "\n本批新领奖励 " + money(msg.NewRewardUSD)
		for _, g := range msg.Sites {
			for _, r := range g.Runs {
				lines = append(lines, fmt.Sprintf("%s / %s · #%d · %s（%s）· %s%s", g.Name, r.Account, r.ID, g.Day, g.Timezone, stateText(r), rewardText(r)))
			}
		}
	} else if msg.Run != nil {
		r := msg.Run
		prefix += fmt.Sprintf("\n%s / %s\n任务 #%d · 目标 %s（%s）\n%s", r.Site, r.Account, r.ID, r.Day, r.Timezone, stateText(*r))
		if r.RemoteDay != "" && r.RemoteDay != r.Day {
			prefix += "\n原站回执计入 " + r.RemoteDay + "，目标日仍待核对。请核对原站换日时间，目标日记录出现后可在执行记录中点「只读核对」。"
		} else if msg.Type == "run.alert" {
			prefix += "\n" + reasonText(r.Reason)
		}
	} else {
		prefix += "\n这是一条测试消息，接收端配置已生效。"
	}
	text := prefix
	shown := 0
	for _, line := range lines {
		if len(text)+len(line)+100 > budget {
			break
		}
		text += "\n" + line
		shown++
	}
	omitted := msg.OmittedCount + len(lines) - shown
	if omitted > 0 {
		text += fmt.Sprintf("\n另有 %d 个账号，详见执行记录。", omitted)
	}
	return text
}
func rewardText(r RunView) string {
	if r.RewardValue == nil {
		return ""
	}
	switch r.RewardSource {
	case "quota_usd", "custom_usd":
		return " · $" + *r.RewardValue
	case "current_rate_usd", "balance_estimate_usd":
		return " · 估算 $" + *r.RewardValue
	case "quota":
		return " · " + *r.RewardValue + " quota"
	default:
		return " · 原值 " + *r.RewardValue
	}
}
func stateText(r RunView) string {
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action") {
		return "已暂停"
	}
	if s := map[string]string{"signed": "新签", "already_signed": "此前已签", "confirmed": "已核实", "failed": "失败", "needs_action": "需处理", "unknown": "待确认", "expired": "过期"}[r.State]; s != "" {
		return s
	}
	return "待执行/核对"
}
