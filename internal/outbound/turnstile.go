package outbound

import (
	"bytes"
	"net/http"
	"strings"
)

const Turnstile = "turnstile"

func TurnstileMessage(values ...string) bool {
	for _, value := range values {
		switch strings.TrimRight(strings.ToLower(strings.TrimSpace(value)), ".!！。") {
		case "turnstile_required", "turnstile_verification_failed", "turnstile_token_required",
			"turnstile required", "turnstile token is empty", "turnstile token is required", "turnstile token required",
			"turnstile verification required", "turnstile verification failed",
			"turnstile verification failed, please refresh and try again",
			"turnstile token 为空", "turnstile token 為空", "turnstile 校验失败，请刷新重试", "turnstile 驗證失敗，請重新整理後再試":
			return true
		}
	}
	return false
}

func TurnstilePage(raw []byte) bool {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		return false
	}
	html := strings.ToLower(string(raw))
	return strings.Contains(html, "challenges.cloudflare.com/turnstile/") ||
		strings.Contains(html, "cf-turnstile") || strings.Contains(html, ">turnstile<")
}

func TurnstileFailure(resp *http.Response, interstitial bool) *Failure {
	return &Failure{Code: "interaction_required", Challenge: Turnstile, HTTP: resp.StatusCode,
		RetryAfter: RetryAfter(resp.Header.Get("Retry-After")), UncertainWrite: interstitial || resp.StatusCode >= 500}
}
