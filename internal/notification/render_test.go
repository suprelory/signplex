package notification

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Compare the visible fields and paragraph breaks independently of each
// channel's rich text. The fixtures here contain no user-supplied markup.
func chatBodies(msg Message) map[string]string {
	_, ding := renderDingTalkMarkdown(msg, "")
	card := renderFeishuCard(msg, "")
	var blocks []string
	for _, el := range card["elements"].([]map[string]any) {
		if el["tag"] == "markdown" {
			blocks = append(blocks, el["content"].(string))
		}
	}
	bodies := map[string]string{
		"telegram": renderTelegramHTML(msg),
		"wecom":    renderWeComMarkdown(msg),
		"dingtalk": ding,
		"feishu":   strings.Join(blocks, "\n\n"),
	}
	markup := regexp.MustCompile("(?m)^#{3,4} |<[^>]+>|\\*\\*|`|  $")
	for channel, body := range bodies {
		body = markup.ReplaceAllString(body, "")
		if channel != "feishu" {
			_, body, _ = strings.Cut(body, "\n")
		}
		bodies[channel] = strings.TrimPrefix(body, "\n")
	}
	return bodies
}

func TestChatSummaryParagraphs(t *testing.T) {
	runs := []RunView{
		{ID: 809, SiteID: "one", Site: "星河 API", Account: "主账号", State: "signed", Kind: "custom-http", RewardSource: "custom_usd", RewardValue: new("0.2500"), newly: true},
		{ID: 810, SiteID: "two", Site: "云帆服务", Account: "备用账号", State: "already_signed"},
		{ID: 811, SiteID: "two", Site: "云帆服务", Account: "日常账号", State: "confirmed"},
		{ID: 812, SiteID: "one", Site: "星河 API", Account: "工作账号", State: "needs_action", Reason: "auth_invalid"},
	}
	for i := range runs {
		runs[i].Day, runs[i].Timezone = "2026-12-26", "Asia/Shanghai"
	}
	const expected = `方式：定时签到
目标日：2026-12-26
时区：Asia/Shanghai
完成：新签 1 · 已签 1 · 已核实 1
异常：需处理 1
本批新领：$0.25

站点：星河 API
账号：工作账号
状态：⚠️ 需处理
原因：凭据无效
任务：#812

账号：主账号
状态：✅ 新签
奖励：$0.25

站点：云帆服务
账号：日常账号
状态：✅ 已核实

账号：备用账号
状态：☑️ 已签`
	for channel, body := range chatBodies(summaryMessage("batch", "scheduled", 0, runs, false)) {
		if body != expected {
			t.Errorf("%s: unexpected summary\n%s", channel, body)
		}
	}
	for channel, body := range chatBodies(summaryMessage("batch", "scheduled", 0, runs, true)) {
		for _, r := range runs {
			task := fmt.Sprintf("任务：#%d", r.ID)
			if strings.Contains(body, "账号：") || strings.Contains(body, r.Account) || strings.Count(body, task) != 1 || !strings.Contains(body, task+"\n状态：") {
				t.Errorf("%s: invalid masked account %d\n%s", channel, r.ID, body)
			}
		}
	}
}

func TestChatSingleAndTestMessages(t *testing.T) {
	r := RunView{ID: 812, Site: "星河 API", Account: "工作账号", Day: "2026-12-26", Timezone: "Asia/Shanghai", State: "needs_action", Reason: "auth_invalid"}
	msg := Message{Type: "run.alert", Trigger: "manual", Run: &r}
	const alert = `站点：星河 API
账号：工作账号
状态：⚠️ 需处理
原因：凭据无效
建议：请前往「站点详情」核对或更换账号凭据。
任务：#812

方式：手动签到
目标日：2026-12-26
时区：Asia/Shanghai`
	for channel, body := range chatBodies(msg) {
		if body != alert {
			t.Errorf("%s: unexpected alert\n%s", channel, body)
		}
	}
	r.State, r.Reason, r.RemoteDay = "unknown", "private-response", "2026-02-30"
	for channel, body := range chatBodies(msg) {
		if strings.Count(body, "执行记录") != 1 || strings.Contains(body, "private-response") || strings.Contains(body, "回执日") || strings.Contains(body, "只读核对") {
			t.Errorf("%s: unsafe or redundant fallback\n%s", channel, body)
		}
	}
	r.Account, r.RemoteDay = "#812", "2026-12-25"
	for channel, body := range chatBodies(msg) {
		if !strings.Contains(body, "站点：星河 API\n任务：#812\n状态：⏳ 待确认\n原因：原站回执日期与目标日期不一致\n目标日：2026-12-26\n回执日：2026-12-25\n时区：Asia/Shanghai\n建议：") ||
			!strings.Contains(body, "只读核对") || strings.Count(body, "#812") != 1 || strings.Count(body, "目标日：") != 1 || strings.Count(body, "时区：") != 1 {
			t.Errorf("%s: incorrect receipt date comparison\n%s", channel, body)
		}
	}
	msg.Type = "run.recovered"
	r.State, r.RewardSource, r.RewardValue = "confirmed", "log_usd", new("0.25")
	for channel, body := range chatBodies(msg) {
		if body != "站点：星河 API\n任务：#812\n状态：✅ 已核实\n奖励：$0.25\n\n方式：手动签到\n目标日：2026-12-26\n时区：Asia/Shanghai" {
			t.Errorf("%s: recovery contains obsolete details\n%s", channel, body)
		}
	}
	for channel, body := range chatBodies(Message{Type: "channel.test"}) {
		if body != "通知渠道已连接。\n签到结果将按订阅设置发送到这里。" {
			t.Errorf("%s: unexpected test message\n%s", channel, body)
		}
	}
}

func TestSummaryRetryAndPaused(t *testing.T) {
	next := time.Date(2026, 12, 26, 0, 15, 0, 0, time.UTC).Unix()
	retry := RunView{ID: 814, SiteID: "one", Site: "北辰服务", Account: "开发账号", Day: "2026-12-26", Timezone: "Asia/Shanghai", Kind: "custom-http", State: "failed", Reason: "rate_limit", NextTry: &next}
	paused := RunView{ID: 815, SiteID: "two", Site: "云帆服务", Account: "备用账号", Day: "2026-12-25", Timezone: "UTC", State: "unknown", Reason: "paused"}
	msg := summaryMessage("batch", "scheduled", 0, []RunView{paused, retry}, false)
	for channel, body := range chatBodies(msg) {
		if body != "方式：定时签到\n总计：2 个账号\n进度：处理中 1 · 已暂停 1\n\n站点：北辰服务\n目标日：2026-12-26\n时区：Asia/Shanghai\n账号：开发账号\n状态：⏳ 等待重试\n原因：原站限流\n下次重试：08:15\n\n站点：云帆服务\n目标日：2026-12-25\n时区：UTC\n账号：备用账号\n状态：⏸ 已暂停" {
			t.Errorf("%s: unexpected progress summary\n%s", channel, body)
		}
	}
	retry.Day = "2026-12-25"
	if got := retry.retryTime(); got != "2026-12-26 08:15" {
		t.Errorf("unexpected next-day retry %q", got)
	}
	for _, tc := range []struct {
		zone string
		ts   int64
	}{{"invalid/zone", next}, {"", next}, {"UTC", 0}, {"UTC", -1}, {"UTC", 1 << 62}} {
		retry.Timezone, retry.NextTry = tc.zone, &tc.ts
		if got := retry.retryTime(); got != "" {
			t.Errorf("invalid retry time %q for %+v", got, tc)
		}
	}
	retry.Kind, retry.NextTry = "new-api", &next
	if retry.retryTime() != "" {
		t.Error("displayed a retry for a terminal failure")
	}
}

func TestSummaryParagraphBudget(t *testing.T) {
	r := RunView{ID: 11, SiteID: "one", Site: "站点一", Account: strings.Repeat("⭐<&", 25), State: "failed", Reason: "network", Timezone: "UTC", Day: "2026-12-26"}
	other := r
	other.ID = 12
	msg := summaryMessage("batch", "manual", 0, []RunView{r, other}, false)
	for name, f := range map[string]messageFormat{"telegram": telegramFormat, "wecom": wecomFormat, "dingtalk": dingTalkFormat, "feishu": feishuFormat} {
		all, _ := f.groups(msg, true, 10000)
		exact := f.size(all)
		if got, n := f.groups(msg, true, exact); got != all || n != "" || strings.Count(got, "状态：") != 2 {
			t.Errorf("%s: exact fit dropped a paragraph", name)
		}
		got, n := f.groups(msg, true, exact-1)
		if f.size(got+n) >= exact || strings.Count(got, "状态：") != 1 || !strings.Contains(got, "网络连接失败") || !strings.Contains(n, "另有 1 个账号") {
			t.Errorf("%s: incorrect paragraph truncation: %s%s", name, got, n)
		}
		if got, n := f.groups(msg, true, f.size(n)+f.size("站点：站点一")); got != "" || !strings.Contains(n, "另有 2 个账号") {
			t.Errorf("%s: orphan header or incorrect notice: %s%s", name, got, n)
		}
	}
	msg.Truncated, msg.OmittedCount = true, 1
	for channel, body := range chatBodies(msg) {
		if !strings.Contains(body, "站点：站点一\n目标日：2026-12-26\n时区：UTC") {
			t.Errorf("%s: wrongly shared a date from an incomplete snapshot\n%s", channel, body)
		}
	}
}
