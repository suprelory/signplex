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

func rewardInline(r RunView) string {
	return strings.TrimPrefix(rewardText(r), " · ")
}

func renderTelegramHTML(msg Message) string {
	const budget = 3800
	prefix := "<b>" + html.EscapeString(messageTitle(msg)) + "</b>"
	trigger := triggerText(msg.Trigger)
	var lines []string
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
		for _, g := range msg.Sites {
			for i, r := range g.Runs {
				line := html.EscapeString(stateText(r)) + " · " + html.EscapeString(r.Account)
				if reward := rewardInline(r); reward != "" {
					line += " · <code>" + html.EscapeString(reward) + "</code>"
				}
				if detail := runDetail(r); detail != "" {
					line += "\n  <i>" + html.EscapeString(detail) + "</i>"
					if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
						line += fmt.Sprintf(" · <code>#%d</code>", r.ID)
					}
				}
				if i == 0 {
					header := "\n<b>" + html.EscapeString(g.Name) + "</b>"
					if !shared {
						header += "\n" + html.EscapeString(g.Day+" · "+g.Timezone)
					}
					line = header + "\n" + line
				}
				lines = append(lines, line)
			}
		}
	} else if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n" + html.EscapeString(trigger)
		}
		line := html.EscapeString(stateText(*r)) + " · " + html.EscapeString(r.Account)
		if reward := rewardInline(*r); reward != "" {
			line += " · <code>" + html.EscapeString(reward) + "</code>"
		}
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
	text := prefix
	shown := 0
	reserve := utf8.RuneCountInString(fmt.Sprintf("\n\n<i>另有 %d 个账号，详见执行记录。</i>", msg.OmittedCount+len(lines)))
	for _, line := range lines {
		if utf8.RuneCountInString(text)+utf8.RuneCountInString("\n"+line)+reserve > budget {
			break
		}
		text += "\n" + line
		shown++
	}
	omitted := msg.OmittedCount + len(lines) - shown
	if omitted > 0 {
		text += fmt.Sprintf("\n\n<i>另有 %d 个账号，详见执行记录。</i>", omitted)
	}
	return text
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
	var lines []string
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
		for _, g := range msg.Sites {
			for i, r := range g.Runs {
				line := wecomStateText(r) + " · " + escapeMarkdown(r.Account)
				if reward := rewardInline(r); reward != "" {
					line += " · `" + escapeMarkdown(reward) + "`"
				}
				if detail := runDetail(r); detail != "" {
					detailText := escapeMarkdown(detail)
					if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
						detailText += fmt.Sprintf(" · #%d", r.ID)
					}
					line += "\n> <font color=\"comment\">" + detailText + "</font>"
				}
				if i == 0 {
					header := "\n**" + escapeMarkdown(g.Name) + "**"
					if !shared {
						header += fmt.Sprintf(" <font color=\"comment\">%s · %s</font>", escapeMarkdown(g.Day), escapeMarkdown(g.Timezone))
					}
					line = header + "\n" + line
				}
				lines = append(lines, line)
			}
		}
	} else if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n<font color=\"comment\">" + trigger + "</font>"
		}
		line := wecomStateText(*r) + " · " + escapeMarkdown(r.Account)
		if reward := rewardInline(*r); reward != "" {
			line += " · `" + escapeMarkdown(reward) + "`"
		}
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
	text := prefix
	shown := 0
	reserve := len(fmt.Sprintf("\n\n<font color=\"comment\">另有 %d 个账号，详见执行记录。</font>", msg.OmittedCount+len(lines)))
	for _, line := range lines {
		if len(text)+len("\n"+line)+reserve > budget {
			break
		}
		text += "\n" + line
		shown++
	}
	omitted := msg.OmittedCount + len(lines) - shown
	if omitted > 0 {
		text += fmt.Sprintf("\n\n<font color=\"comment\">另有 %d 个账号，详见执行记录。</font>", omitted)
	}
	return text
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
	var lines []string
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
		for _, g := range msg.Sites {
			for i, r := range g.Runs {
				line := "- " + stateText(r) + " · " + escapeMarkdown(r.Account)
				if reward := rewardInline(r); reward != "" {
					line += " · `" + escapeMarkdown(reward) + "`"
				}
				if detail := runDetail(r); detail != "" {
					detailText := escapeMarkdown(detail)
					if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
						detailText += fmt.Sprintf(" · #%d", r.ID)
					}
					line += "  \n  " + detailText
				}
				if i == 0 {
					header := "\n#### " + escapeMarkdown(g.Name)
					if !shared {
						header += "\n" + escapeMarkdown(g.Day+" · "+g.Timezone)
					}
					line = header + "\n\n" + line
				}
				lines = append(lines, line)
			}
		}
	} else if msg.Run != nil {
		r := msg.Run
		if trigger != "" {
			prefix += "\n\n" + trigger
		}
		line := stateText(*r) + " · " + escapeMarkdown(r.Account)
		if reward := rewardInline(*r); reward != "" {
			line += " · `" + escapeMarkdown(reward) + "`"
		}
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
	text := prefix
	shown := 0
	reserve := len(footer) + len(fmt.Sprintf("\n\n另有 %d 个账号，详见执行记录。", msg.OmittedCount+len(lines)))
	for _, line := range lines {
		if len(text)+len("\n"+line)+reserve > budget {
			break
		}
		text += "\n" + line
		shown++
	}
	omitted := msg.OmittedCount + len(lines) - shown
	if omitted > 0 {
		text += fmt.Sprintf("\n\n另有 %d 个账号，详见执行记录。", omitted)
	}
	return title, text + footer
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

		var lines []string
		for _, g := range msg.Sites {
			for i, r := range g.Runs {
				line := stateText(r) + " · " + escapeMarkdown(r.Account)
				if reward := rewardInline(r); reward != "" {
					line += " · **" + escapeMarkdown(reward) + "**"
				}
				if detail := runDetail(r); detail != "" {
					detailText := escapeMarkdown(detail)
					if r.Account != "#"+strconv.FormatInt(r.ID, 10) {
						detailText += fmt.Sprintf(" · #%d", r.ID)
					}
					line += "\n  <font color='grey'>" + detailText + "</font>"
				}
				if i == 0 {
					header := "**" + escapeMarkdown(g.Name) + "**"
					if len(lines) > 0 {
						header = "\n" + header
					}
					if !shared {
						header += "\n<font color='grey'>" + escapeMarkdown(g.Day+" · "+g.Timezone) + "</font>"
					}
					line = header + "\n" + line
				}
				lines = append(lines, line)
			}
		}

		used := len(summaryContent) + len(safeText(keyword, 50))
		reserve := len(fmt.Sprintf("另有 %d 个账号，详见执行记录。", msg.OmittedCount+len(lines)))
		var body []string
		shown := 0
		for _, line := range lines {
			if used+len(line)+2+reserve > budget {
				break
			}
			body = append(body, line)
			used += len(line) + 1
			shown++
		}
		if len(body) > 0 {
			elements = append(elements, map[string]any{"tag": "hr"}, md(strings.Join(body, "\n")))
		}
		if omitted := msg.OmittedCount + len(lines) - shown; omitted > 0 {
			notes = append(notes, fmt.Sprintf("另有 %d 个账号，详见执行记录。", omitted))
		}
	} else if msg.Run != nil {
		r := msg.Run
		var parts []string
		if trigger != "" {
			parts = append(parts, "<font color='grey'>"+trigger+"</font>")
		}
		line := stateText(*r) + " · " + escapeMarkdown(r.Account)
		if reward := rewardInline(*r); reward != "" {
			line += " · **" + escapeMarkdown(reward) + "**"
		}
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
