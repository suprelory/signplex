package notification

import (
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

// Each header includes its leading separator. An account and its details are
// indivisible, and a site's header is charged only for its first retained row.
type summaryFormat struct {
	size   func(string) int
	header func(SiteGroup) string
	row    func(RunView) string
	notice string
}

func byteSize(s string) int { return len(s) }

func (f summaryFormat) render(msg Message, available int) (body, notice string) {
	order := rankedRuns(msg.Sites)
	omitted := msg.OmittedCount + len(order)
	headers := make([]string, len(msg.Sites))
	rows := make([]string, len(order))
	total := 0
	for i, site := range msg.Sites {
		if len(site.Runs) > 0 {
			headers[i] = "\n\n" + f.header(site)
			total += f.size(headers[i])
		}
	}
	for i, ref := range order {
		rows[i] = "\n" + f.row(msg.Sites[ref.site].Runs[ref.run])
		total += f.size(rows[i])
	}
	if total > available || msg.OmittedCount > 0 {
		available -= f.size(fmt.Sprintf(f.notice, omitted))
	}
	groups := make([]strings.Builder, len(msg.Sites))
	for i, ref := range order {
		group := &groups[ref.site]
		cost := f.size(rows[i])
		if group.Len() == 0 {
			cost += f.size(headers[ref.site])
		}
		if cost > available {
			continue
		}
		if group.Len() == 0 {
			group.WriteString(headers[ref.site])
		}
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

func telegramAccount(r RunView) string {
	line := html.EscapeString(stateText(r)) + " · " + html.EscapeString(r.Account)
	if reward := rewardText(r); reward != "" {
		line += " · <code>" + html.EscapeString(reward) + "</code>"
	}
	return line
}

func markdownAccount(r RunView, label, marker string) string {
	line := label + " · " + escapeMarkdown(r.Account)
	if reward := rewardText(r); reward != "" {
		line += " · " + marker + escapeMarkdown(reward) + marker
	}
	return line
}

func markdownDetail(r RunView) string {
	detail := escapeMarkdown(runDetail(r))
	if detail != "" && r.Account != "#"+strconv.FormatInt(r.ID, 10) {
		detail += fmt.Sprintf(" · #%d", r.ID)
	}
	return detail
}

func renderTelegramHTML(msg Message) string {
	const budget = 3800
	prefix := "<b>" + html.EscapeString(messageTitle(msg)) + "</b>"
	trigger := triggerText(msg.Trigger)
	if msg.Counts != nil {
		prefix += "\n"
		if trigger != "" {
			prefix += html.EscapeString(trigger) + " · "
		}
		prefix += fmt.Sprintf("%d 个账号", msg.Counts.Total)
		sharedDay, sharedTZ, shared := sharedDayZone(msg.Sites)
		if shared {
			prefix += "\n" + html.EscapeString(sharedDay+" · "+sharedTZ)
		}
		if counts := countText(*msg.Counts); counts != "" {
			prefix += "\n" + html.EscapeString(counts)
		}
		if msg.Counts.Signed > 0 {
			prefix += "\n本批新领奖励 <code>" + html.EscapeString(money(msg.NewRewardUSD)) + "</code>"
		}
		format := summaryFormat{
			size:   utf8.RuneCountInString,
			notice: "\n\n<i>另有 %d 个账号，详见执行记录。</i>",
			header: func(g SiteGroup) string {
				header := "<b>" + html.EscapeString(g.Name) + "</b>"
				if !shared {
					header += "\n" + html.EscapeString(g.Day+" · "+g.Timezone)
				}
				return header
			},
			row: func(r RunView) string {
				line := telegramAccount(r)
				if detail := runDetail(r); detail != "" {
					line += "\n  <i>" + html.EscapeString(detail) + "</i>"
					if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
						line += fmt.Sprintf(" · <code>#%d</code>", r.ID)
					}
				}
				return line
			},
		}
		body, notice := format.render(msg, budget-format.size(prefix))
		return prefix + body + notice
	}
	if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n" + html.EscapeString(trigger)
		}
		line := telegramAccount(*r)
		prefix += "\n\n<b>" + html.EscapeString(r.Site) + "</b>\n" + html.EscapeString(r.Day+" · "+r.Timezone) + "\n" + line
		if detail := runDetail(*r); detail != "" {
			prefix += "\n\n<i>" + html.EscapeString(detail) + "</i>"
		}
		if msg.Type == "run.alert" || (r.RemoteDay != "" && r.RemoteDay != r.Day) {
			prefix += "\n" + html.EscapeString(alertAdvice(*r))
		}
		if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
			prefix += fmt.Sprintf("\n\n任务 <code>#%d</code>", r.ID)
		}
	} else {
		prefix += "\n\n通知渠道已连接。\n签到结果将按订阅设置发送到这里。"
	}
	return prefix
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
	// WeCom markdown supports up to 4096 UTF-8 bytes.
	const budget = 3800
	prefix := "### " + messageTitle(msg)
	trigger := triggerText(msg.Trigger)
	if msg.Counts != nil {
		meta := fmt.Sprintf("**%d** 个账号", msg.Counts.Total)
		if trigger != "" {
			meta = trigger + " · " + meta
		}
		prefix += "\n> " + meta
		sharedDay, sharedTZ, shared := sharedDayZone(msg.Sites)
		if shared {
			prefix += fmt.Sprintf("\n> <font color=\"comment\">%s · %s</font>", escapeMarkdown(sharedDay), escapeMarkdown(sharedTZ))
		}
		if counts := countText(*msg.Counts); counts != "" {
			prefix += "\n> " + counts
		}
		if msg.Counts.Signed > 0 {
			prefix += "\n> 本批新领奖励 **" + escapeMarkdown(money(msg.NewRewardUSD)) + "**"
		}
		format := summaryFormat{
			size:   byteSize,
			notice: "\n\n<font color=\"comment\">另有 %d 个账号，详见执行记录。</font>",
			header: func(g SiteGroup) string {
				header := "**" + escapeMarkdown(g.Name) + "**"
				if !shared {
					header += fmt.Sprintf(" <font color=\"comment\">%s · %s</font>", escapeMarkdown(g.Day), escapeMarkdown(g.Timezone))
				}
				return header
			},
			row: func(r RunView) string {
				line := markdownAccount(r, wecomStateText(r), "`")
				if detail := markdownDetail(r); detail != "" {
					line += "\n> <font color=\"comment\">" + detail + "</font>"
				}
				return line
			},
		}
		body, notice := format.render(msg, budget-len(prefix))
		return prefix + body + notice
	}
	if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n<font color=\"comment\">" + trigger + "</font>"
		}
		line := markdownAccount(*r, wecomStateText(*r), "`")
		prefix += fmt.Sprintf("\n\n**%s**\n<font color=\"comment\">%s · %s</font>\n%s", escapeMarkdown(r.Site), escapeMarkdown(r.Day), escapeMarkdown(r.Timezone), line)
		if detail := runDetail(*r); detail != "" {
			prefix += "\n\n> " + escapeMarkdown(detail)
		}
		if msg.Type == "run.alert" || (r.RemoteDay != "" && r.RemoteDay != r.Day) {
			prefix += "\n> <font color=\"comment\">" + escapeMarkdown(alertAdvice(*r)) + "</font>"
		}
		if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
			prefix += fmt.Sprintf("\n\n<font color=\"comment\">任务 #%d</font>", r.ID)
		}
	} else {
		prefix += "\n\n通知渠道已连接。\n<font color=\"comment\">签到结果将按订阅设置发送到这里。</font>"
	}
	return prefix
}

func renderDingTalkMarkdown(msg Message, keyword string) (string, string) {
	const budget = 3500
	title := messageTitle(msg)
	prefix := "### " + title
	footer := ""
	if keyword != "" {
		footer = "\n\n— " + safeText(keyword, 50)
	}
	trigger := triggerText(msg.Trigger)
	if msg.Counts != nil {
		meta := fmt.Sprintf("**%d** 个账号", msg.Counts.Total)
		if trigger != "" {
			meta = trigger + " · " + meta
		}
		prefix += "\n\n> " + meta
		sharedDay, sharedTZ, shared := sharedDayZone(msg.Sites)
		if shared {
			prefix += "  \n> " + escapeMarkdown(sharedDay+" · "+sharedTZ)
		}
		if counts := countText(*msg.Counts); counts != "" {
			prefix += "  \n> " + counts
		}
		if msg.Counts.Signed > 0 {
			prefix += "  \n> 本批新领奖励 **" + escapeMarkdown(money(msg.NewRewardUSD)) + "**"
		}
		format := summaryFormat{
			size:   byteSize,
			notice: "\n\n另有 %d 个账号，详见执行记录。",
			header: func(g SiteGroup) string {
				header := "#### " + escapeMarkdown(g.Name)
				if !shared {
					header += "\n" + escapeMarkdown(g.Day+" · "+g.Timezone)
				}
				return header + "\n"
			},
			row: func(r RunView) string {
				line := "- " + markdownAccount(r, stateText(r), "`")
				if detail := markdownDetail(r); detail != "" {
					line += "  \n  " + detail
				}
				return line
			},
		}
		body, notice := format.render(msg, budget-len(prefix)-len(footer))
		return title, prefix + body + notice + footer
	}
	if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n\n" + trigger
		}
		line := markdownAccount(*r, stateText(*r), "`")
		prefix += fmt.Sprintf("\n\n#### %s\n\n%s · %s  \n%s", escapeMarkdown(r.Site), escapeMarkdown(r.Day), escapeMarkdown(r.Timezone), line)
		if detail := runDetail(*r); detail != "" {
			prefix += "\n\n> " + escapeMarkdown(detail)
		}
		if msg.Type == "run.alert" || (r.RemoteDay != "" && r.RemoteDay != r.Day) {
			prefix += "\n\n" + escapeMarkdown(alertAdvice(*r))
		}
		if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
			prefix += fmt.Sprintf("\n\n任务 `#%d`", r.ID)
		}
	} else {
		prefix += "\n\n通知渠道已连接。  \n签到结果将按订阅设置发送到这里。"
	}
	return title, prefix + footer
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
	trigger := triggerText(msg.Trigger)
	elements := []map[string]any{}
	notes := []string{}
	md := func(content string) map[string]any {
		return map[string]any{"tag": "markdown", "content": content}
	}

	if msg.Counts != nil {
		var summary []string
		meta := fmt.Sprintf("**%d** 个账号", msg.Counts.Total)
		if trigger != "" {
			meta = trigger + " · " + meta
		}
		summary = append(summary, meta)
		sharedDay, sharedTZ, shared := sharedDayZone(msg.Sites)
		if shared {
			summary = append(summary, escapeMarkdown(sharedDay+" · "+sharedTZ))
		}
		if counts := countText(*msg.Counts); counts != "" {
			summary = append(summary, counts)
		}
		if msg.Counts.Signed > 0 {
			summary = append(summary, "本批新领奖励 **"+escapeMarkdown(money(msg.NewRewardUSD))+"**")
		}
		summaryContent := strings.Join(summary, "\n")
		elements = append(elements, md(summaryContent))
		format := summaryFormat{
			size:   byteSize,
			notice: "另有 %d 个账号，详见执行记录。",
			header: func(g SiteGroup) string {
				header := "**" + escapeMarkdown(g.Name) + "**"
				if !shared {
					header += "\n<font color='grey'>" + escapeMarkdown(g.Day+" · "+g.Timezone) + "</font>"
				}
				return header
			},
			row: func(r RunView) string {
				line := markdownAccount(r, stateText(r), "**")
				if detail := markdownDetail(r); detail != "" {
					line += "\n  <font color='grey'>" + detail + "</font>"
				}
				return line
			},
		}
		body, notice := format.render(msg, budget-len(summaryContent)-len(safeText(keyword, 50)))
		if body != "" {
			elements = append(elements, map[string]any{"tag": "hr"}, md(strings.TrimPrefix(body, "\n\n")))
		}
		if notice != "" {
			notes = append(notes, notice)
		}
	} else if msg.Run != nil {
		r := msg.Run
		var parts []string
		if trigger != "" {
			parts = append(parts, "<font color='grey'>"+trigger+"</font>")
		}
		line := markdownAccount(*r, stateText(*r), "**")
		parts = append(parts, "**"+escapeMarkdown(r.Site)+"**\n<font color='grey'>"+escapeMarkdown(r.Day+" · "+r.Timezone)+"</font>\n"+line)
		if detail := runDetail(*r); detail != "" {
			parts = append(parts, escapeMarkdown(detail))
		}
		if msg.Type == "run.alert" || (r.RemoteDay != "" && r.RemoteDay != r.Day) {
			parts = append(parts, "<font color='grey'>"+escapeMarkdown(alertAdvice(*r))+"</font>")
		}
		elements = append(elements, md(strings.Join(parts, "\n\n")))
		if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
			notes = append(notes, fmt.Sprintf("任务 #%d", r.ID))
		}
	} else {
		elements = append(elements, md("通知渠道已连接。\n签到结果将按订阅设置发送到这里。"))
	}

	if keyword != "" {
		notes = append(notes, safeText(keyword, 50))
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
