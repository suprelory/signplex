package agentrouter

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"signplex/internal/outbound"
)

var successMessage = regexp.MustCompile(`签到成功|\bdaily check-?in success(?:ful(?:ly)?)?\b`)
var negativeMessage = regexp.MustCompile(`未|没有|没能|没签到|失败|取消|撤销|无效|(?:非|无|不(?:是|算|曾|会|能|代表|表示)?)(?:每日|今日)?签到|\b(?:not|never|no|false|unsuccessful(?:ly)?|failed|failure|cancelled|reversed)\b`)
var usdRewardMessage = regexp.MustCompile(`增加额度[\s\p{Zs}]*[$＄][\s\p{Zs}]*([0-9]+(?:\.[0-9]+)?)[\s\p{Zs}]*额度`)

type LogEvidence struct {
	At        int64
	Found     bool
	HTTP      int
	Detail    string
	RewardUSD *string
}

// Return only local descriptions. Neither credentials nor redirect parameters belong in history.
func (c *Client) redirectTarget(from *url.URL, resp *http.Response) (canonicalLog bool, detail string) {
	locations := resp.Header.Values("Location")
	if len(locations) != 1 || locations[0] == "" || strings.ContainsAny(locations[0], "#\\") {
		return false, "重定向目标缺失或无法识别"
	}
	target, err := from.Parse(locations[0])
	if err != nil || target.User != nil || target.Opaque != "" {
		return false, "重定向目标无法识别"
	}
	host := target.Host
	if target.Scheme == "https" && target.Port() == "443" || target.Scheme == "http" && target.Port() == "80" {
		host = strings.TrimSuffix(host, ":"+target.Port())
	}
	if target.Scheme != c.base.Scheme || !strings.EqualFold(host, c.base.Host) {
		return false, "重定向指向其他来源"
	}
	fullLog := strings.TrimSuffix(c.base.EscapedPath(), "/") + LogPath
	query, queryErr := url.ParseQuery(target.RawQuery)
	if (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusPermanentRedirect) &&
		from.EscapedPath() == fullLog && target.EscapedPath() == strings.TrimSuffix(fullLog, "/") &&
		!target.ForceQuery && queryErr == nil && (target.RawQuery == "" || query.Encode() == from.Query().Encode()) {
		return true, fmt.Sprintf("HTTP %d 将日志路径规范化为 /api/log/self", resp.StatusCode)
	}
	if strings.HasSuffix(strings.TrimSuffix(target.Path, "/"), "/login") {
		return false, "重定向指向登录页"
	}
	return false, "重定向指向其他站内地址"
}

func logItems(root map[string]any, page int) ([]any, bool, bool) {
	data, _ := root["data"].(map[string]any)
	items, ok := data["items"].([]any)
	if !ok {
		items, ok = root["items"].([]any)
	}
	if !ok {
		items, ok = root["data"].([]any)
	}
	for _, meta := range []map[string]any{data, root} {
		if more, exists := meta["has_more"].(bool); exists {
			return items, more, ok
		}
		if next, valid := integer(meta["next_page"]); valid {
			return items, next > int64(page), ok
		}
		if pages, valid := integer(meta["total_pages"]); valid {
			return items, int64(page) < pages, ok
		}
		if total, valid := integer(meta["total"]); valid {
			return items, int64(page*20) < total, ok
		}
	}
	return items, false, ok
}

func matchLog(item any, id, start, end int64) (int64, bool) {
	row, _ := item.(map[string]any)
	kind, ok := integer(row["type"])
	if !ok || kind != 4 {
		return 0, false
	}
	if v, exists := row["user_id"]; exists {
		if n, ok := integer(v); !ok || n != id {
			return 0, false
		}
	}
	at, ok := integer(row["created_at"])
	content, _ := row["content"].(string)
	content = strings.ToLower(content)
	if !ok || at < start || at > end || !successMessage.MatchString(content) || negativeMessage.MatchString(content) {
		return 0, false
	}
	return at, true
}

func rewardUSD(content string) *string {
	// The amount must belong to the award phrase, not another dollar value in the log.
	// Keep the decimal text intact; a missing or ambiguous amount does not invalidate a check-in.
	matches := usdRewardMessage.FindAllStringSubmatch(content, 2)
	if len(matches) != 1 || len(matches[0][1]) > 128 {
		return nil
	}
	return new(matches[0][1])
}

func (c *Client) Logs(ctx context.Context, s *Session, day string, loc *time.Location) (e LogEvidence, f *outbound.Failure) {
	if s.ID <= 0 {
		return e, &outbound.Failure{Code: "identity_unverified"}
	}
	start, err := time.ParseInLocation(time.DateOnly, day, loc)
	if err != nil {
		return e, &outbound.Failure{Code: "date_mismatch"}
	}
	end := min(c.now().Unix(), start.AddDate(0, 0, 1).Unix()-1)
	if end < start.Unix() {
		return e, &outbound.Failure{Code: "date_mismatch"}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := LogPath
	for page := 1; page <= 3; page++ {
		query := fmt.Sprintf("?p=%d&page_size=20&type=4&start_timestamp=%d&end_timestamp=%d", page, start.Unix(), end)
		r, f := c.request(ctx, path+query, s, s.ID, nil)
		if r.canonicalLogRedirect && f.RetryAfter == 0 {
			e.Detail = f.Detail
			path = strings.TrimSuffix(LogPath, "/")
			if !c.CanRead(*s, path) {
				e.HTTP = r.http
				return e, &outbound.Failure{Code: "session_scope", HTTP: r.http, Detail: e.Detail}
			}
			r, f = c.request(ctx, path+query, s, s.ID, nil)
		}
		e.HTTP = r.http
		if f != nil {
			f.Detail = strings.TrimSpace(e.Detail + " " + f.Detail)
			return e, f
		}
		items, more, ok := logItems(r.root, page)
		if !ok {
			return e, &outbound.Failure{Code: "invalid_response", HTTP: e.HTTP, Detail: e.Detail}
		}
		for _, item := range items {
			if at, ok := matchLog(item, s.ID, start.Unix(), end); ok && (!e.Found || at < e.At) {
				row, _ := item.(map[string]any)
				content, _ := row["content"].(string)
				e.Found, e.At, e.RewardUSD = true, at, rewardUSD(content)
			}
		}
		if e.Found || !more {
			break
		}
	}
	return e, nil
}
