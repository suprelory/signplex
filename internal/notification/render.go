package notification

import (
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"unicode/utf8"
)

var markdownEscaper = strings.NewReplacer(
	"\\", "\\\\",
	"`", "\\`",
	"*", "\\*",
	"_", "\\_",
	"~", "\\~",
	"[", "\\[",
	"]", "\\]",
	"#", "\\#",
	"<", "&lt;",
	">", "&gt;",
)

func escapeMarkdown(s string) string {
	return markdownEscaper.Replace(s)
}

// The same fields and paragraph boundaries are used by all four chat channels.
// Only trusted markup belongs in the format strings. Escape dynamic values first.
type messageFormat struct {
	lineBreak, site, task, reward, reason, notice string
	escape                                        func(string) string
	state                                         func(RunView) string
	size                                          func(string) int
}

func byteSize(s string) int { return len(s) }

func cardTextSize(s string) int {
	// JSON escaping can substantially expand names containing '&' or quotes.
	encoded, _ := json.Marshal(s)
	return len(encoded) - 2
}

var telegramFormat = messageFormat{
	lineBreak: "\n", site: "<b>站点：%s</b>", task: "<code>%s</code>",
	reward: "<code>%s</code>", reason: "<i>%s</i>", notice: "\n\n<i>另有 %d 个账号，详见执行记录。</i>",
	escape: html.EscapeString, state: stateText, size: utf8.RuneCountInString,
}

var wecomFormat = messageFormat{
	lineBreak: "\n", site: "**站点：%s**", task: "%s",
	reward: "`%s`", reason: "<font color=\"comment\">%s</font>", notice: "\n\n<font color=\"comment\">另有 %d 个账号，详见执行记录。</font>",
	escape: escapeMarkdown, state: wecomStateText, size: byteSize,
}

var dingTalkFormat = messageFormat{
	lineBreak: "  \n", site: "#### 站点：%s", task: "`%s`",
	reward: "`%s`", reason: "%s", notice: "\n\n另有 %d 个账号，详见执行记录。",
	escape: escapeMarkdown, state: stateText, size: byteSize,
}

var feishuFormat = messageFormat{
	lineBreak: "\n", site: "**站点：%s**", task: "%s",
	reward: "**%s**", reason: "<font color='grey'>%s</font>", notice: "另有 %d 个账号，详见执行记录。",
	escape: escapeMarkdown, state: stateText, size: cardTextSize,
}

func (f messageFormat) dates(day, remote, zone string) []string {
	var lines []string
	if day != "" {
		lines = append(lines, "目标日："+f.escape(day))
	}
	if remote != "" {
		lines = append(lines, "回执日："+f.escape(remote))
	}
	if zone != "" {
		lines = append(lines, "时区："+f.escape(zone))
	}
	return lines
}

func (f messageFormat) account(r RunView, event string) string {
	id := "#" + strconv.FormatInt(r.ID, 10)
	task := "任务：" + fmt.Sprintf(f.task, id)
	masked := r.Account == id
	var lines []string
	if masked {
		lines = append(lines, task)
	} else {
		lines = append(lines, "账号："+f.escape(r.Account))
	}
	lines = append(lines, "状态："+f.state(r))
	if reward := rewardText(r); reward != "" {
		lines = append(lines, "奖励："+fmt.Sprintf(f.reward, f.escape(reward)))
	}
	alert := event == "run.alert"
	if event != "run.recovered" {
		if reason := runDetail(r, alert); reason != "" {
			lines = append(lines, "原因："+fmt.Sprintf(f.reason, f.escape(reason)))
		}
		if r.mismatchedDay() {
			if alert {
				lines = append(lines, f.dates(r.Day, r.RemoteDay, r.Timezone)...)
			} else {
				// The summary already shows the target date and zone.
				lines = append(lines, "回执日："+f.escape(r.RemoteDay))
			}
		}
		if next := r.retryTime(); next != "" {
			lines = append(lines, "下次重试："+next)
		}
		if alert {
			lines = append(lines, "建议："+f.escape(alertAdvice(r)))
		}
	}
	var counts Counts
	counts.add(r)
	if !masked && (event != "batch.summary" || counts.issues() > 0) {
		lines = append(lines, task)
	}
	return strings.Join(lines, f.lineBreak)
}

func (f messageFormat) single(msg Message) string {
	r := msg.Run
	if r == nil {
		return "通知渠道已连接。" + f.lineBreak + "签到结果将按订阅设置发送到这里。"
	}
	text := fmt.Sprintf(f.site, f.escape(r.Site)) + f.lineBreak + f.account(*r, msg.Type)
	var context []string
	if trigger := triggerText(msg.Trigger); trigger != "" {
		context = append(context, "方式："+trigger)
	}
	if msg.Type != "run.alert" || !r.mismatchedDay() {
		context = append(context, f.dates(r.Day, "", r.Timezone)...)
	}
	if len(context) > 0 {
		text += "\n\n" + strings.Join(context, f.lineBreak)
	}
	return text
}

func (f messageFormat) summary(msg Message, available int) (meta, body, notice string) {
	c := *msg.Counts
	var lines []string
	if trigger := triggerText(msg.Trigger); trigger != "" {
		lines = append(lines, "方式："+trigger)
	}
	// The issue and all-complete titles already show the batch size.
	if c.issues() == 0 && (c.Total == 0 || c.completed() != c.Total) {
		lines = append(lines, fmt.Sprintf("总计：%d 个账号", c.Total))
	}
	day, zone, shared := msg.sharedDayZone()
	if shared {
		lines = append(lines, f.dates(day, "", zone)...)
	}
	lines = append(lines, countLines(c)...)
	if c.Signed > 0 {
		lines = append(lines, "本批新领："+fmt.Sprintf(f.reward, f.escape(money(msg.NewRewardUSD))))
	}
	meta = strings.Join(lines, f.lineBreak)
	body, notice = f.groups(msg, shared, available-f.size(meta))
	return meta, body, notice
}

// Rank globally, then display by site. Charge the header only when retaining
// its first account, and reserve a blank line between subsequent accounts.
func (f messageFormat) groups(msg Message, shared bool, available int) (body, notice string) {
	const gap = "\n\n"
	order := rankedRuns(msg.Sites)
	omitted := msg.OmittedCount + len(order)
	headers := make([]string, len(msg.Sites))
	rows := make([]string, len(order))
	total := 0
	gapSize := f.size(gap)
	for i, site := range msg.Sites {
		if len(site.Runs) == 0 {
			continue
		}
		lines := []string{fmt.Sprintf(f.site, f.escape(site.Name))}
		if !shared {
			lines = append(lines, f.dates(site.Day, "", site.Timezone)...)
		}
		headers[i] = gap + strings.Join(lines, f.lineBreak) + f.lineBreak
		total += f.size(headers[i]) + (len(site.Runs)-1)*gapSize
	}
	for i, ref := range order {
		rows[i] = f.account(msg.Sites[ref.site].Runs[ref.run], "batch.summary")
		total += f.size(rows[i])
	}
	if total > available || msg.OmittedCount > 0 {
		available -= f.size(fmt.Sprintf(f.notice, omitted))
	}
	groups := make([]strings.Builder, len(msg.Sites))
	for i, ref := range order {
		group := &groups[ref.site]
		separator := gap
		if group.Len() == 0 {
			separator = headers[ref.site]
		}
		cost := f.size(separator) + f.size(rows[i])
		if cost > available {
			continue
		}
		group.WriteString(separator)
		group.WriteString(rows[i])
		available -= cost
		omitted--
	}
	var text strings.Builder
	for i := range groups {
		text.WriteString(groups[i].String())
	}
	if omitted > 0 {
		notice = fmt.Sprintf(f.notice, omitted)
	}
	return text.String(), notice
}

func (f messageFormat) render(msg Message, title, footer string, budget int) string {
	if msg.Counts == nil {
		return title + "\n\n" + f.single(msg) + footer
	}
	prefix := title + f.lineBreak
	meta, body, notice := f.summary(msg, budget-f.size(prefix)-f.size(footer))
	return prefix + meta + body + notice + footer
}

func renderTelegramHTML(msg Message) string {
	return telegramFormat.render(msg, "<b>"+html.EscapeString(messageTitle(msg))+"</b>", "", 3800)
}

func wecomStateText(r RunView) string {
	label := stateText(r)
	if r.retrying() {
		return "<font color=\"comment\">" + label + "</font>"
	}
	if r.Reason == "paused" && (r.State == "unknown" || r.State == "needs_action" || r.State == "failed") {
		return "<font color=\"comment\">" + label + "</font>"
	}
	switch r.State {
	case "signed", "confirmed":
		return "<font color=\"info\">" + label + "</font>"
	case "failed", "needs_action", "unknown", "expired":
		return "<font color=\"warning\">" + label + "</font>"
	default:
		return "<font color=\"comment\">" + label + "</font>"
	}
}

func renderWeComMarkdown(msg Message) string {
	return wecomFormat.render(msg, "### "+messageTitle(msg), "", 3800)
}

func renderDingTalkMarkdown(msg Message, keyword string) (string, string) {
	title := messageTitle(msg)
	footer := ""
	if keyword != "" {
		footer = "\n\n— " + safeText(keyword, 50)
	}
	return title, dingTalkFormat.render(msg, "### "+title, footer, 3500)
}

func feishuHeaderTemplate(msg Message) string {
	switch msg.Type {
	case "batch.summary":
		if msg.Counts != nil {
			if msg.Counts.Failed > 0 || msg.Counts.NeedsAction > 0 {
				return "red"
			}
			if msg.Counts.issues() > 0 || msg.Counts.Pending > 0 {
				return "orange"
			}
			if msg.Counts.Total > 0 && msg.Counts.completed() == msg.Counts.Total {
				return "green"
			}
		}
		return "blue"
	case "run.alert":
		if msg.Run != nil && (msg.Run.State == "failed" || msg.Run.State == "needs_action") {
			return "red"
		}
		return "orange"
	case "run.recovered":
		return "green"
	default:
		return "blue"
	}
}

func renderFeishuCard(msg Message, keyword string) map[string]any {
	const budget = 3500
	title := messageTitle(msg)
	keyword = safeText(keyword, 50)
	elements := []map[string]any{}
	notes := []string{}
	md := func(content string) map[string]any {
		return map[string]any{"tag": "markdown", "content": content}
	}

	if msg.Counts != nil {
		meta, body, notice := feishuFormat.summary(msg, budget-cardTextSize(title)-cardTextSize(keyword))
		elements = append(elements, md(meta))
		if body != "" {
			elements = append(elements, map[string]any{"tag": "hr"}, md(strings.TrimPrefix(body, "\n\n")))
		}
		if notice != "" {
			notes = append(notes, notice)
		}
	} else {
		elements = append(elements, md(feishuFormat.single(msg)))
	}

	if keyword != "" {
		notes = append(notes, keyword)
	}
	if len(notes) > 0 {
		noteEls := make([]map[string]any, 0, len(notes))
		for _, n := range notes {
			noteEls = append(noteEls, map[string]any{"tag": "plain_text", "content": n})
		}
		elements = append(elements, map[string]any{"tag": "note", "elements": noteEls})
	}

	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": feishuHeaderTemplate(msg),
			"title": map[string]any{
				"tag":     "plain_text",
				"content": title,
			},
		},
		"elements": elements,
	}
}
