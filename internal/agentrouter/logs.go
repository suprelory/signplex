package agentrouter

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"signplex/internal/outbound"
)

var successMessage = regexp.MustCompile(`签到成功|\bdaily check-?in success(?:ful(?:ly)?)?\b`)
var negativeMessage = regexp.MustCompile(`未|没有|没能|没签到|失败|取消|撤销|无效|(?:非|无|不(?:是|算|曾|会|能|代表|表示)?)(?:每日|今日)?签到|\b(?:not|never|no|false|unsuccessful(?:ly)?|failed|failure|cancelled|reversed)\b`)

type LogEvidence struct {
	At    int64
	Found bool
	HTTP  int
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
	for page := 1; page <= 3; page++ {
		path := fmt.Sprintf("%s?p=%d&page_size=20&type=4&start_timestamp=%d&end_timestamp=%d", LogPath, page, start.Unix(), end)
		r, f := c.request(ctx, path, s, s.ID, nil)
		e.HTTP = r.http
		if f != nil {
			return e, f
		}
		items, more, ok := logItems(r.root, page)
		if !ok {
			return e, &outbound.Failure{Code: "invalid_response", HTTP: e.HTTP}
		}
		for _, item := range items {
			if at, ok := matchLog(item, s.ID, start.Unix(), end); ok && (!e.Found || at < e.At) {
				e.Found, e.At = true, at
			}
		}
		if e.Found || !more {
			break
		}
	}
	return e, nil
}
