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
	"unicode/utf8"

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
	NextTry      *int64  `json:"next_try_at,omitempty"`
	quota        *int64
	newly        bool
}

func (r RunView) retrying() bool {
	return r.Kind == "custom-http" && r.State == "failed" && r.NextTry != nil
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
	if r.retrying() {
		c.Pending++
		return
	}
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action" || r.State == "failed") {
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
	// Older Sub2API runs saved the reward without a source or unit.
	if r.Kind == "sub2api" && r.RewardSource == "" {
		r.RewardValue, r.RewardSource = runresult.Sub2APIReward(r.RewardValue)
	}
	if r.RewardValue != nil && (len(*r.RewardValue) > 128 || !decimal.MatchString(*r.RewardValue)) {
		r.RewardValue = nil
	}
	switch r.RewardSource {
	case "quota_usd", "custom_usd", "log_usd", "sub2api_usd", "sub2api_raw", "custom_raw", "quota", "current_rate_usd", "status", "receipt":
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
	"business_error": "签到回执未满足成功条件", "auth_invalid": "凭据无效", "status_mapping": "状态响应与配置不匹配", "past_day": "目标日期已过", "interrupted": "执行中断",
	"rate_limit": "原站限流", "remote_unavailable": "原站服务异常", "custom_request_invalid": "请求配置或凭据不完整",
	"date_mismatch": "原站回执日期与目标日期不一致", "no_record": "原站尚无目标日记录", "paused": "已暂停",
	"network": "网络连接失败", "proxy_unavailable": "代理不可用", "proxy_auth": "代理认证失败", "timeout": "请求超时",
	"unauthorized": "凭据无效", "forbidden": "访问被拒绝", "rate_limited": "请求受到限流", "server_error": "原站服务异常",
	"interaction_required": "需要到原站完成交互验证", "identity_changed": "账号身份变化，请核对凭据", "credential_changed": "凭据已变更，请核对原站结果",
	"expired": "任务已过期", "day_expired": "已超过目标业务日", "verification_interrupted": "验证过程被中断",
	"verification_failed": "验证未通过", "verification_unavailable": "验证平台不可用", "verification_timeout": "验证超时",
	"invalid_response": "原站响应无法识别", "custom_response_conflict": "响应条件冲突", "password_rejected": "登录凭据被拒绝",
	"session_expired": "会话已失效", "login_receipt": "登录回执已确认", "config_changed": "站点配置已变更",
	"remote_user_id_required": "需要填写站点用户 ID", "token_rejected": "访问令牌被拒绝",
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

func (c Counts) issues() int {
	return c.Failed + c.NeedsAction + c.Unknown + c.Expired
}

func (c Counts) completed() int {
	return c.Signed + c.AlreadySigned + c.Confirmed
}

func runSeverity(r RunView) int {
	if r.retrying() {
		return 4
	}
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action" || r.State == "failed") {
		return 8
	}
	switch r.State {
	case "needs_action":
		return 0
	case "failed":
		return 1
	case "unknown":
		return 2
	case "expired":
		return 3
	case "signed":
		return 5
	case "confirmed":
		return 6
	case "already_signed":
		return 7
	default:
		return 4
	}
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
	for k, g := range groups {
		sort.Slice(g.Runs, func(i, j int) bool {
			si, sj := runSeverity(g.Runs[i]), runSeverity(g.Runs[j])
			if si != sj {
				return si < sj
			}
			if g.Runs[i].Account != g.Runs[j].Account {
				return g.Runs[i].Account < g.Runs[j].Account
			}
			return g.Runs[i].ID < g.Runs[j].ID
		})
		g.NewRewardUSD = rewards[k].NewRewardUSD
		msg.Sites = append(msg.Sites, *g)
	}
	sort.Slice(msg.Sites, func(i, j int) bool {
		a, b := msg.Sites[i], msg.Sites[j]
		ai, bi := a.Counts.issues() > 0, b.Counts.issues() > 0
		if ai != bi {
			return ai
		}
		ap, bp := a.Counts.Pending > 0, b.Counts.Pending > 0
		if ap != bp {
			return ap
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Timezone != b.Timezone {
			return a.Timezone < b.Timezone
		}
		return a.SiteID < b.SiteID
	})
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
	var parts []string
	for _, item := range []struct {
		label string
		count int
	}{
		{"新签", c.Signed}, {"已签", c.AlreadySigned}, {"已核实", c.Confirmed},
		{"失败", c.Failed}, {"需处理", c.NeedsAction}, {"待确认", c.Unknown},
		{"过期", c.Expired}, {"已暂停", c.Paused}, {"处理中", c.Pending},
	} {
		if item.count > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", item.label, item.count))
		}
	}
	return strings.Join(parts, " · ")
}

func amountText(value string) string {
	if strings.Contains(value, ".") {
		value = strings.TrimRight(strings.TrimRight(value, "0"), ".")
	}
	if value == "-0" {
		return "0"
	}
	return value
}
func money(value *string) string {
	if value == nil {
		return "金额未知"
	}
	return "$" + amountText(*value)
}
func summaryTitle(c Counts) string {
	if issues := c.issues(); issues > 0 {
		return fmt.Sprintf("⚠️ SignPlex · 签到汇总（%d 项异常 / 共 %d 个）", issues, c.Total)
	}
	if c.Pending > 0 {
		return fmt.Sprintf("⏳ SignPlex · 签到汇总（仍有 %d 个处理中）", c.Pending)
	}
	if c.Total > 0 && c.completed() == c.Total {
		return fmt.Sprintf("✅ SignPlex · 签到汇总（%d/%d 完成）", c.Total, c.Total)
	}
	return "📋 SignPlex · 签到汇总"
}

func sharedDayZone(sites []SiteGroup) (string, string, bool) {
	if len(sites) == 0 || sites[0].Day == "" || sites[0].Timezone == "" {
		return "", "", false
	}
	day, tz := sites[0].Day, sites[0].Timezone
	for _, g := range sites[1:] {
		if g.Day != day || g.Timezone != tz {
			return "", "", false
		}
	}
	return day, tz, true
}

func textSize(kind, s string) int {
	if kind == "telegram" {
		return utf8.RuneCountInString(s)
	}
	return len(s)
}

func alertAdvice(r RunView) string {
	if r.RemoteDay != "" && r.RemoteDay != r.Day {
		return "目标日记录出现后，可在「执行记录」中点「只读核对」。"
	}
	switch r.Reason {
	case "auth_invalid", "unauthorized", "token_rejected", "password_rejected", "session_expired", "identity_changed":
		return "请前往「站点详情」核对或更换账号凭据。"
	case "proxy_unavailable", "proxy_auth":
		return "请前往「全局设置 → 网络设置」检查代理配置。"
	case "remote_user_id_required":
		return "请前往「站点详情」补充该账号的数字站点用户 ID。"
	case "interaction_required":
		return "请到原站完成交互验证后，再在「执行记录」中核对或重试。"
	case "status_mapping", "custom_request_invalid", "custom_response_conflict", "config_changed":
		return "请检查站点请求与响应配置后重试。"
	case "verification_failed", "verification_unavailable", "verification_timeout", "verification_interrupted":
		return "请检查「全局设置 → 验证平台」状态与额度后重试。"
	default:
		return "请在「执行记录」中查看详情并核对原站结果。"
	}
}

func messageTitle(msg Message) string {
	if msg.Type == "batch.summary" && msg.Counts != nil {
		return summaryTitle(*msg.Counts)
	}
	if title := map[string]string{
		"batch.summary": "📋 SignPlex · 签到汇总",
		"run.alert":     "⚠️ SignPlex · 签到需处理",
		"run.recovered": "✅ SignPlex · 签到已恢复",
		"channel.test":  "🔔 SignPlex · 通知测试",
	}[msg.Type]; title != "" {
		return title
	}
	return "📋 SignPlex · 通知"
}

func triggerText(trigger string) string {
	return map[string]string{"manual": "手动签到", "scheduled": "定时签到"}[trigger]
}

func renderMessage(msg Message, kind, keyword string) string {
	budget := 3500
	switch kind {
	case "telegram":
		budget = 3800
	case "wecom":
		budget = 1800
	}
	prefix := messageTitle(msg)
	footer := ""
	if keyword != "" {
		footer = "\n\n— " + safeText(keyword, 50)
	}
	trigger := triggerText(msg.Trigger)
	var lines []string
	if msg.Counts != nil {
		prefix += "\n"
		if trigger != "" {
			prefix += trigger + " · "
		}
		prefix += fmt.Sprintf("%d 个账号", msg.Counts.Total)
		sharedDay, sharedTZ, shared := sharedDayZone(msg.Sites)
		if shared {
			prefix += fmt.Sprintf("\n%s · %s", sharedDay, sharedTZ)
		}
		if counts := countText(*msg.Counts); counts != "" {
			prefix += "\n" + counts
		}
		if msg.Counts.Signed > 0 {
			prefix += "\n本批新领奖励 " + money(msg.NewRewardUSD)
		}
		for _, g := range msg.Sites {
			for i, r := range g.Runs {
				line := stateText(r) + " · " + r.Account + rewardText(r)
				if detail := runDetail(r); detail != "" {
					line += "\n  " + detail
					if r.Account != fmt.Sprintf("#%d", r.ID) {
						line += fmt.Sprintf(" · #%d", r.ID)
					}
				}
				if i == 0 {
					if shared {
						line = fmt.Sprintf("\n%s\n%s", g.Name, line)
					} else {
						line = fmt.Sprintf("\n%s\n%s · %s\n%s", g.Name, g.Day, g.Timezone, line)
					}
				}
				lines = append(lines, line)
			}
		}
	} else if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n" + trigger
		}
		prefix += fmt.Sprintf("\n\n%s\n%s · %s\n%s · %s%s", r.Site, r.Day, r.Timezone, stateText(*r), r.Account, rewardText(*r))
		if detail := runDetail(*r); detail != "" {
			prefix += "\n\n" + detail
		}
		if msg.Type == "run.alert" || (r.RemoteDay != "" && r.RemoteDay != r.Day) {
			prefix += "\n" + alertAdvice(*r)
		}
		if r.Account != fmt.Sprintf("#%d", r.ID) {
			prefix += fmt.Sprintf("\n\n任务 #%d", r.ID)
		}
	} else {
		prefix += "\n\n通知渠道已连接。\n签到结果将按订阅设置发送到这里。"
	}
	text := prefix
	shown := 0
	reserve := textSize(kind, footer) + textSize(kind, fmt.Sprintf("\n\n另有 %d 个账号，详见执行记录。", msg.OmittedCount+len(lines)))
	for _, line := range lines {
		if textSize(kind, text)+textSize(kind, "\n"+line)+reserve > budget {
			break
		}
		text += "\n" + line
		shown++
	}
	omitted := msg.OmittedCount + len(lines) - shown
	if omitted > 0 {
		text += fmt.Sprintf("\n\n另有 %d 个账号，详见执行记录。", omitted)
	}
	return text + footer
}

func runDetail(r RunView) string {
	if r.RemoteDay != "" && r.RemoteDay != r.Day {
		return "原站回执计入 " + r.RemoteDay + "，目标日仍待核对"
	}
	if r.Reason == "" || r.Reason == "paused" || runresult.Complete(r.State) {
		return ""
	}
	if r.Kind == "custom-http" && r.Reason == "no_record" {
		return "状态查询仍显示未签到"
	}
	return reasonText(r.Reason)
}

func rewardText(r RunView) string {
	if r.RewardValue == nil {
		return ""
	}
	value := amountText(*r.RewardValue)
	switch r.RewardSource {
	case "quota_usd", "custom_usd", "log_usd", "sub2api_usd":
		return " · $" + value
	case "current_rate_usd":
		return " · 估算 $" + value
	case "quota":
		return " · " + value + " quota"
	default:
		return " · 原值 " + value
	}
}
func stateText(r RunView) string {
	if r.retrying() {
		return "⏳ 等待重试"
	}
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action" || r.State == "failed") {
		return "⏸ 已暂停"
	}
	if s := map[string]string{"signed": "✅ 新签", "already_signed": "☑️ 已签", "confirmed": "✅ 已核实", "failed": "❌ 失败", "needs_action": "⚠️ 需处理", "unknown": "⏳ 待确认", "expired": "⌛ 过期"}[r.State]; s != "" {
		return s
	}
	return "⏳ 处理中"
}
