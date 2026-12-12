package notification

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSummaryGroupsAccountsAndPreservesResults(t *testing.T) {
	runs := []RunView{
		{ID: 809, SiteID: "one", Site: "示例站", Account: "主账号", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "signed", RewardValue: new("0.250000"), RewardSource: "custom_usd", newly: true},
		{ID: 810, SiteID: "one", Site: "示例站", Account: "备用账号", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "already_signed", RewardValue: new("9"), RewardSource: "custom_usd"},
		{ID: 811, SiteID: "two", Site: "另一站", Account: "日常账号", Kind: "new-api", Day: "2026-11-30", Timezone: "America/New_York", State: "unknown", Reason: "date_mismatch", RemoteDay: "2026-11-29"},
	}
	msg := summaryMessage("batch", "scheduled", time.Now().Unix(), runs, false)
	if msg.Sites[0].Name != "另一站" || msg.Sites[1].Name != "示例站" {
		t.Fatalf("abnormal site should sort first: %+v", msg.Sites)
	}
	text := renderMessage(msg, "telegram", "")
	for _, want := range []string{"⚠️ SignPlex · 签到汇总（1 项异常 / 共 3 个）", "定时签到 · 3 个账号", "新签 1 · 已签 1 · 待确认 1", "本批新领奖励 $0.25", "主账号 · $0.25", "备用账号 · $9", "原站回执计入 2026-11-29", "#811"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Index(text, "另一站") > strings.Index(text, "示例站") {
		t.Fatalf("abnormal site did not appear before normal site: %s", text)
	}
	for _, once := range []string{"示例站", "Asia/Shanghai", "另一站", "America/New_York"} {
		if strings.Count(text, once) != 1 {
			t.Fatalf("group field %q should appear once: %s", once, text)
		}
	}
	if strings.Contains(text, "失败 0") || strings.Contains(text, "0.250000") || strings.Contains(text, "#809") {
		t.Fatal("summary contains redundant detail", text)
	}

	hidden := renderMessage(summaryMessage("batch", "scheduled", time.Now().Unix(), runs, true), "wecom", "")
	for _, r := range runs {
		if strings.Contains(hidden, r.Account) {
			t.Fatal("account name was not hidden", hidden)
		}
	}
	if strings.Count(hidden, "#811") != 1 {
		t.Fatal("hidden account repeated its task ID", hidden)
	}
}

func TestRunMessagesRetainActionAndExactAmounts(t *testing.T) {
	r := RunView{ID: 812, Site: "示例站", Account: "工作账号", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "unknown", Reason: "no_record"}
	text := renderMessage(Message{Type: "run.alert", Trigger: "manual", Run: &r}, "dingtalk", "签到助手")
	for _, want := range []string{"手动签到", "状态查询仍显示未签到", "执行记录", "任务 #812"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if !strings.HasSuffix(text, "\n\n— 签到助手") || strings.HasPrefix(text, "签到助手") {
		t.Fatalf("keyword should be placed in footer: %s", text)
	}
	for _, tc := range []struct{ reason, want string }{
		{"auth_invalid", "更换账号凭据"},
		{"proxy_auth", "检查代理配置"},
		{"remote_user_id_required", "数字站点用户 ID"},
		{"interaction_required", "交互验证"},
		{"status_mapping", "请求与响应配置"},
		{"verification_timeout", "验证平台"},
	} {
		alertRun := r
		alertRun.Reason = tc.reason
		alertText := renderMessage(Message{Type: "run.alert", Run: &alertRun}, "feishu", "")
		if !strings.Contains(alertText, tc.want) {
			t.Fatalf("reason %q missing tailored advice %q in %s", tc.reason, tc.want, alertText)
		}
	}
	r.RemoteDay = "2026-11-30"
	text = renderMessage(Message{Type: "run.alert", Run: &r}, "feishu", "")
	if !strings.Contains(text, "2026-12-01") || !strings.Contains(text, "原站回执计入 2026-11-30") || !strings.Contains(text, "只读核对") {
		t.Fatal("date reconciliation details were lost", text)
	}
	r.RemoteDay, r.State, r.Reason = r.Day, "confirmed", ""
	r.Account = "#812"
	for _, tc := range []struct{ value, source, want string }{
		{"9007199254740993.010000", "custom_usd", "$9007199254740993.01"},
		{"25.000000", "log_usd", "$25"},
		{"0.000000", "quota_usd", "$0"},
		{"0.000000000001", "current_rate_usd", "估算 $0.000000000001"},
		{"150000", "quota", "150000 quota"},
		{"300", "custom_raw", "原值 300"},
	} {
		r.RewardValue, r.RewardSource = &tc.value, tc.source
		r = safeRun(r, false)
		text = renderMessage(Message{Type: "run.recovered", Run: &r}, "telegram", "")
		if !strings.Contains(text, tc.want) || !strings.Contains(text, "已核实") || strings.Count(text, "#812") != 1 || strings.Contains(text, "只读核对") {
			t.Fatal("recovery changed the amount or retained an old warning", text)
		}
	}
}

func TestSub2APIRewardMessages(t *testing.T) {
	for _, tc := range []struct {
		name, source, state, total, detail string
		value                              *string
		newly                              bool
	}{
		{name: "USD", source: "sub2api_usd", state: "signed", value: new("25.000000"), newly: true, total: "$25", detail: " · $25"},
		{name: "legacy scientific notation", state: "signed", value: new("2.5e1"), newly: true, total: "$25", detail: " · $25"},
		{name: "zero", source: "sub2api_usd", state: "signed", value: new("0"), newly: true, total: "$0", detail: " · $0"},
		{name: "missing", state: "signed", newly: true, total: "金额未知"},
		{name: "confirmed", source: "sub2api_usd", state: "confirmed", value: new("25"), total: "$0", detail: " · $25"},
		{name: "unverified", source: "sub2api_usd", state: "verifying", value: new("25"), total: "$0"},
		{name: "text", state: "signed", value: new("secret upstream text"), newly: true, total: "$0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := RunView{ID: 813, SiteID: "panel", Site: "Sub2API", Account: "主账号", Kind: "sub2api", Day: "2026-12-01", Timezone: "UTC", State: tc.state, RewardValue: tc.value, RewardSource: tc.source, newly: tc.newly}
			msg := summaryMessage("batch", "manual", time.Now().Unix(), []RunView{r}, false)
			text := renderMessage(msg, "telegram", "")
			if money(msg.NewRewardUSD) != tc.total {
				t.Fatal("incorrect Sub2API total", msg.NewRewardUSD, tc.total)
			}
			if tc.state == "signed" {
				if !strings.Contains(text, "本批新领奖励 "+tc.total) {
					t.Fatal("missing Sub2API reward line", text)
				}
			} else if strings.Contains(text, "本批新领奖励") {
				t.Fatal("unexpected reward line without newly signed runs", text)
			}
			if tc.detail != "" && !strings.Contains(text, "主账号"+tc.detail) {
				t.Fatal("missing Sub2API reward", text)
			}
			if tc.detail == "" && msg.Sites[0].Runs[0].RewardValue != nil {
				t.Fatal("unsafe or unconfirmed reward", text)
			}
			if strings.Contains(text, "secret upstream text") || strings.Contains(text, "2.5e1") {
				t.Fatal("unprocessed upstream reward", text)
			}
		})
	}
}

func TestGroupedMessageTruncationKeepsCompleteEntries(t *testing.T) {
	var runs []RunView
	for i := range 50 {
		runs = append(runs, RunView{ID: int64(i + 1), SiteID: "site", Site: strings.Repeat("站点", 50), Account: strings.Repeat("账号", 50), Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "unknown", Reason: "network"})
	}
	msg := summaryMessage("batch", "scheduled", time.Now().Unix(), runs, true)
	msg.OmittedCount = 3
	msg.Counts.Total += 3
	for _, kind := range []string{"telegram", "feishu", "dingtalk", "wecom"} {
		text := renderMessage(msg, kind, strings.Repeat("关键字", 20))
		limit := 3500
		switch kind {
		case "telegram":
			limit = 3800
		case "wecom":
			limit = 1800
		}
		if textSize(kind, text) > limit || !utf8.ValidString(text) || !strings.Contains(text, "53 个账号") || !strings.Contains(text, "另有") || !strings.Contains(text, "\n\n— ") {
			t.Fatal(kind, textSize(kind, text), text)
		}
		if strings.Count(text, "⏳ 待确认 · #") != strings.Count(text, "网络连接失败") {
			t.Fatal("truncation separated an account from its reason", text)
		}
	}
}

func TestSummaryDynamicTitlesSharedDateAndSeverityOrder(t *testing.T) {
	okRuns := []RunView{
		{ID: 1, SiteID: "z", Site: "B站", Account: "账号B", Kind: "new-api", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "already_signed"},
		{ID: 2, SiteID: "a", Site: "A站", Account: "账号A", Kind: "new-api", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "confirmed"},
	}
	okText := renderMessage(summaryMessage("b1", "scheduled", time.Now().Unix(), okRuns, false), "telegram", "")
	if !strings.HasPrefix(okText, "✅ SignPlex · 签到汇总（2/2 完成）") {
		t.Fatalf("unexpected all-ok title: %s", okText)
	}
	if strings.Count(okText, "2026-12-01 · Asia/Shanghai") != 1 {
		t.Fatalf("shared day/timezone should appear once: %s", okText)
	}
	if strings.Contains(okText, "本批新领奖励") {
		t.Fatalf("reward line should be omitted when no runs are newly signed: %s", okText)
	}
	if strings.Index(okText, "A站") > strings.Index(okText, "B站") {
		t.Fatalf("normal sites should sort by name: %s", okText)
	}

	pendingRuns := []RunView{
		{ID: 3, SiteID: "one", Site: "示例站", Account: "主账号", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "failed", NextTry: new(int64(1796000000))},
	}
	pendingText := renderMessage(summaryMessage("b2", "manual", time.Now().Unix(), pendingRuns, false), "telegram", "")
	if !strings.HasPrefix(pendingText, "⏳ SignPlex · 签到汇总（仍有 1 个处理中）") {
		t.Fatalf("unexpected pending title: %s", pendingText)
	}

	mixed := make([]RunView, 0, 41)
	for i := range 40 {
		mixed = append(mixed, RunView{ID: int64(i + 1), SiteID: "one", Site: "正常站", Account: strings.Repeat("长账号名", 10) + string(rune('A'+i%26)), Kind: "new-api", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "already_signed"})
	}
	mixed = append(mixed, RunView{ID: 99, SiteID: "two", Site: "异常站", Account: "故障账号", Kind: "new-api", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "needs_action", Reason: "auth_invalid"})
	truncated := renderMessage(summaryMessage("b3", "scheduled", time.Now().Unix(), mixed, false), "wecom", "")
	if len(truncated) > 1800 || !strings.Contains(truncated, "异常站") || !strings.Contains(truncated, "故障账号") || !strings.Contains(truncated, "凭据无效") || !strings.Contains(truncated, "另有") {
		t.Fatalf("truncation should keep abnormal account ahead of normal accounts: %s", truncated)
	}
}

func TestPlatformRichRenderersAndEscaping(t *testing.T) {
	runs := []RunView{
		{ID: 901, SiteID: "s1", Site: "<主站> *A* & [B]", Account: "<b>alice_1</b>", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "needs_action", Reason: "auth_invalid"},
		{ID: 902, SiteID: "s1", Site: "<主站> *A* & [B]", Account: "bob`2`", Kind: "custom-http", Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "signed", RewardValue: new("1.500000"), RewardSource: "custom_usd", newly: true},
	}
	msg := summaryMessage("b-rich", "scheduled", time.Now().Unix(), runs, false)

	tg := renderTelegramHTML(msg)
	for _, want := range []string{"<b>⚠️ SignPlex · 签到汇总（1 项异常 / 共 2 个）</b>", "&lt;主站&gt; *A* &amp; [B]", "&lt;b&gt;alice_1&lt;/b&gt;", "<code>$1.5</code>", "<code>#901</code>", "<i>凭据无效</i>"} {
		if !strings.Contains(tg, want) {
			t.Fatalf("telegram HTML missing %q in %s", want, tg)
		}
	}
	if strings.Contains(tg, "<b>alice_1</b>") || strings.Contains(tg, "<主站>") {
		t.Fatalf("telegram HTML failed to escape raw tags: %s", tg)
	}

	wc := renderWeComMarkdown(msg)
	for _, want := range []string{"### ⚠️ SignPlex · 签到汇总（1 项异常 / 共 2 个）", "<font color=\"warning\">⚠️ 需处理</font>", "<font color=\"info\">✅ 新签</font>", "&lt;主站&gt; \\*A\\* & \\[B\\]", "bob\\`2\\`", "`$1.5`"} {
		if !strings.Contains(wc, want) {
			t.Fatalf("wecom markdown missing %q in %s", want, wc)
		}
	}

	dtTitle, dtText := renderDingTalkMarkdown(msg, "签到_关键词")
	if dtTitle != "⚠️ SignPlex · 签到汇总（1 项异常 / 共 2 个）" {
		t.Fatalf("unexpected dingtalk title: %q", dtTitle)
	}
	if !strings.HasSuffix(dtText, "\n\n— 签到_关键词") || !strings.Contains(dtText, "#### &lt;主站&gt; \\*A\\* & \\[B\\]") || !strings.Contains(dtText, "`$1.5`") {
		t.Fatalf("unexpected dingtalk markdown: %s", dtText)
	}

	card := renderFeishuCard(msg, "飞书_关键词")
	cardJSON, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	cardStr := string(cardJSON)
	for _, want := range []string{`"template":"red"`, `"content":"⚠️ SignPlex · 签到汇总（1 项异常 / 共 2 个）"`, `"tag":"hr"`, `"content":"飞书_关键词"`, "凭据无效"} {
		if !strings.Contains(cardStr, want) {
			t.Fatalf("feishu card missing %q in %s", want, cardStr)
		}
	}

	okMsg := summaryMessage("b-ok", "manual", time.Now().Unix(), []RunView{runs[1]}, false)
	okCard, _ := json.Marshal(renderFeishuCard(okMsg, ""))
	if !strings.Contains(string(okCard), `"template":"green"`) {
		t.Fatalf("all-ok feishu card should use green header: %s", okCard)
	}

	alertMsg := Message{Type: "run.alert", Trigger: "manual", Run: &RunView{ID: 903, Site: "<S>", Account: "*u*", Day: "2026-12-01", Timezone: "UTC", State: "unknown", Reason: "proxy_auth"}}
	alertCard, _ := json.Marshal(renderFeishuCard(alertMsg, ""))
	if !strings.Contains(string(alertCard), `"template":"orange"`) || !strings.Contains(string(alertCard), "检查代理配置") {
		t.Fatalf("unknown alert feishu card mismatch: %s", alertCard)
	}

	var many []RunView
	for i := range 80 {
		many = append(many, RunView{ID: int64(i + 1), SiteID: "site", Site: strings.Repeat("站点", 30), Account: strings.Repeat("账号", 30), Day: "2026-12-01", Timezone: "Asia/Shanghai", State: "unknown", Reason: "network"})
	}
	big := summaryMessage("b-big", "scheduled", time.Now().Unix(), many, true)
	if tgBig := renderTelegramHTML(big); utf8.RuneCountInString(tgBig) > 3800 || !strings.Contains(tgBig, "另有") {
		t.Fatalf("telegram HTML exceeded budget: %d", utf8.RuneCountInString(tgBig))
	}
	if wcBig := renderWeComMarkdown(big); len(wcBig) > 3800 || !strings.Contains(wcBig, "另有") {
		t.Fatalf("wecom markdown exceeded budget: %d", len(wcBig))
	}
	if _, dtBig := renderDingTalkMarkdown(big, "关键词"); len(dtBig) > 3500 || !strings.Contains(dtBig, "另有") || !strings.HasSuffix(dtBig, "\n\n— 关键词") {
		t.Fatalf("dingtalk markdown exceeded budget: %d", len(dtBig))
	}
	if fsBig, err := json.Marshal(renderFeishuCard(big, "关键词")); err != nil || len(fsBig) > 16<<10 || !strings.Contains(string(fsBig), "另有") || !strings.Contains(string(fsBig), "关键词") {
		t.Fatalf("feishu card exceeded budget: %d %v", len(fsBig), err)
	}
}
