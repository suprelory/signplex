package service

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"signplex/internal/outbound"
)

const defaultProxyTestURL = "https://www.cloudflare.com/cdn-cgi/trace"

type ProxyTestInput struct {
	ProxyID   string  `json:"proxy_id"`
	Revision  *int    `json:"revision"`
	ProxyURL  *string `json:"proxy_url"`
	TargetURL string  `json:"target_url"`
}

type ProxyTestResult struct {
	Outcome    string `json:"outcome"`
	HTTP       int    `json:"http_status,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

func testTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultProxyTestURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "#\\") ||
		strings.HasSuffix(u.Host, ":") || strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(u.Host, "[") {
		return "", InvalidInput("测试目标须为完整的 HTTP 或 HTTPS 地址，不可含凭据或片段")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", InvalidInput("测试目标端口应在 1 至 65535 之间")
		}
	}
	return u.String(), nil
}

func (c Config) TestProxy(ctx context.Context, input ProxyTestInput) (ProxyTestResult, error) {
	var result ProxyTestResult
	target, err := testTarget(input.TargetURL)
	if err != nil {
		return result, err
	}
	var route outbound.Route
	switch {
	case input.ProxyURL != nil && input.ProxyID == "" && input.Revision == nil:
		u, err := outbound.Parse(*input.ProxyURL)
		if err != nil {
			return result, InvalidInput(err.Error())
		}
		route, err = outbound.NewRoute("draft", u)
		if err != nil {
			return result, InvalidInput("无法使用该代理地址")
		}
	case input.ProxyURL == nil && input.ProxyID != "" && input.Revision != nil && *input.Revision > 0:
		route, err = c.savedProxyRoute(ctx, input.ProxyID, *input.Revision)
		if err != nil {
			return result, err
		}
	default:
		return result, InvalidInput("请提供一个代理地址，或已保存代理的 ID 和修订版本")
	}
	defer route.Close()
	ua, err := c.UserAgent(ctx)
	if err != nil {
		return result, err
	}
	start := time.Now()
	resp, failure := outbound.ProbeGET(ctx, outbound.NewHTTPClient(route.Transport), target, ua)
	result.DurationMS = time.Since(start).Milliseconds()
	if failure != nil {
		result.Outcome, result.HTTP = failure.Code, failure.HTTP
	} else {
		resp.Body.Close()
		result.Outcome, result.HTTP = "responded", resp.StatusCode
	}
	return result, nil
}
