package notification

import (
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
	text := renderMessage(msg, "telegram", "")
	for _, want := range []string{"定时签到 · 3 个账号", "新签 1 · 已签 1 · 待确认 1", "本批新领奖励 $0.25", "主账号 · $0.25", "备用账号 · $9", "原站回执计入 2026-11-29", "#811"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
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
	for _, want := range []string{"签到助手\n", "手动签到", "状态查询仍显示未签到", "执行记录", "任务 #812"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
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
			if !strings.Contains(text, "本批新领奖励 "+tc.total) {
				t.Fatal("incorrect Sub2API total", text)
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
		if kind == "wecom" {
			limit = 1800
		}
		if len(text) > limit || !utf8.ValidString(text) || !strings.Contains(text, "53 个账号") || !strings.Contains(text, "另有") {
			t.Fatal(kind, len(text), text)
		}
		if strings.Count(text, "⏳ 待确认 · #") != strings.Count(text, "网络连接失败") {
			t.Fatal("truncation separated an account from its reason", text)
		}
	}
}
