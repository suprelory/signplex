package anyrouter

import (
	"context"
	"strings"

	"signplex/internal/outbound"
)

func protectionCookie(name string) bool {
	switch name {
	case "acw_tc", "cdn_sec_tc", "acw_sc__v2":
		return true
	}
	return false
}

func challengePage(raw []byte) string {
	s := strings.ToLower(strings.TrimSpace(string(raw)))
	if strings.HasPrefix(s, "<") {
		switch {
		case strings.Contains(s, "acw_sc__v2"):
			return "acw_sc__v2"
		case strings.Contains(s, "/cdn-cgi/challenge-platform"), strings.Contains(s, "cf-chl-"):
			return "cloudflare"
		case strings.Contains(s, "turnstile"):
			return outbound.Turnstile
		case strings.Contains(s, "captcha"):
			return "captcha"
		}
	}
	return ""
}

func (c *Client) userAgent(ctx context.Context) (string, error) {
	if c.pinnedUA != "" {
		return c.pinnedUA, nil
	}
	ua, err := c.ua(ctx)
	if err == nil {
		c.pinnedUA = ua
	}
	return ua, err
}
