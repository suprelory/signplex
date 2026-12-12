package notification

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Outcome struct {
	HTTP       int
	Code       string
	Retry      bool
	RetryAfter time.Duration
	ProviderID string
}

func signature(key string, data []byte) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write(data)
	return h.Sum(nil)
}

func send(ctx context.Context, kind string, d Destination, payload []byte, now time.Time, transport http.RoundTripper) Outcome {
	var msg Message
	if json.Unmarshal(payload, &msg) != nil {
		return Outcome{Code: "invalid_payload"}
	}
	endpoint := d.URL
	body := payload
	timestamp := strconv.FormatInt(now.Unix(), 10)
	var wire any
	switch kind {
	case "telegram":
		endpoint = "https://api.telegram.org/bot" + d.BotToken + "/sendMessage"
		data := map[string]any{"chat_id": d.ChatID, "text": renderTelegramHTML(msg), "parse_mode": "HTML", "link_preview_options": map[string]bool{"is_disabled": true}}
		if d.ThreadID > 0 {
			data["message_thread_id"] = d.ThreadID
		}
		wire = data
	case "feishu":
		data := map[string]any{"msg_type": "interactive", "card": renderFeishuCard(msg, d.Keyword)}
		if d.Secret != "" {
			data["timestamp"] = timestamp
			data["sign"] = base64.StdEncoding.EncodeToString(signature(timestamp+"\n"+d.Secret, nil))
		}
		wire = data
	case "dingtalk":
		u, err := url.Parse(endpoint)
		if err != nil {
			return Outcome{Code: "invalid_destination"}
		}
		if d.Secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", base64.StdEncoding.EncodeToString(signature(d.Secret, []byte(ts+"\n"+d.Secret))))
			u.RawQuery = q.Encode()
		}
		endpoint = u.String()
		title, text := renderDingTalkMarkdown(msg, d.Keyword)
		wire = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": title, "text": text}}
	case "wecom":
		wire = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": renderWeComMarkdown(msg)}}
	case "webhook":
	default:
		return Outcome{Code: "invalid_destination"}
	}
	if wire != nil {
		var err error
		body, err = json.Marshal(wire)
		if err != nil {
			return Outcome{Code: "invalid_payload"}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Outcome{Code: "invalid_destination"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SignPlex/notifications")
	if kind == "webhook" {
		req.Header.Set("Idempotency-Key", msg.EventID)
		if d.Bearer != "" {
			req.Header.Set("Authorization", "Bearer "+d.Bearer)
		}
		if d.Secret != "" {
			req.Header.Set("X-SignPlex-Timestamp", timestamp)
			req.Header.Set("X-SignPlex-Signature", "v1="+hex.EncodeToString(signature(d.Secret, append([]byte(timestamp+"."), body...))))
		}
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		code := "network"
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			code = "timeout"
		}
		if errors.Is(err, context.Canceled) {
			code = "interrupted"
		}
		return Outcome{Code: code, Retry: true}
	}
	defer res.Body.Close()
	out := Outcome{HTTP: res.StatusCode, RetryAfter: retryAfter(res.Header.Get("Retry-After"), now)}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		switch {
		case res.StatusCode == 429:
			out.Code = "rate_limited"
			out.Retry = true
		case res.StatusCode == 408 || res.StatusCode >= 500:
			out.Code = "provider_unavailable"
			out.Retry = true
		case res.StatusCode == 401 || res.StatusCode == 403:
			out.Code = "invalid_credentials"
		case res.StatusCode >= 300 && res.StatusCode < 400:
			out.Code = "redirect_refused"
		default:
			out.Code = "provider_rejected"
		}
		if kind == "telegram" && res.StatusCode == http.StatusTooManyRequests {
			// Telegram normally returns retry_after in the JSON body of HTTP 429.
			var limited struct {
				Parameters struct {
					RetryAfter int64 `json:"retry_after"`
				} `json:"parameters"`
			}
			raw, e := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
			if e == nil && len(raw) <= 64<<10 && json.Unmarshal(raw, &limited) == nil && limited.Parameters.RetryAfter > 0 {
				out.RetryAfter = max(out.RetryAfter, time.Duration(min(limited.Parameters.RetryAfter, int64(30*24*3600)))*time.Second)
			}
		}
		return out
	}
	if kind == "webhook" {
		return out
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10+1))
	if err != nil {
		out.Code = "network"
		out.Retry = true
		return out
	}
	if len(raw) > 64<<10 {
		out.Code = "protocol_error"
		return out
	}
	var reply struct {
		OK         *bool `json:"ok"`
		Code       *int  `json:"code"`
		StatusCode *int  `json:"StatusCode"`
		ErrCode    *int  `json:"errcode"`
		ErrorCode  *int  `json:"error_code"`
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
		} `json:"parameters"`
		Result struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		out.Code = "protocol_error"
		return out
	}
	var code *int
	switch kind {
	case "telegram":
		if reply.OK == nil {
			out.Code = "protocol_error"
			return out
		}
		if *reply.OK {
			if reply.Result.MessageID <= 0 {
				out.Code = "protocol_error"
			} else {
				out.ProviderID = strconv.FormatInt(reply.Result.MessageID, 10)
			}
			return out
		}
		code = reply.ErrorCode
		if reply.Parameters.RetryAfter > 0 {
			out.RetryAfter = max(out.RetryAfter, time.Duration(min(reply.Parameters.RetryAfter, int64(30*24*3600)))*time.Second)
		}
	case "feishu":
		code = reply.Code
		if code == nil {
			code = reply.StatusCode
		}
	default:
		code = reply.ErrCode
	}
	if code == nil {
		out.Code = "protocol_error"
		return out
	}
	if *code == 0 && kind != "telegram" {
		return out
	}
	out.Code = "provider_rejected"
	switch kind {
	case "telegram":
		switch {
		case *code == 429:
			out.Code = "rate_limited"
			out.Retry = true
		case *code >= 500:
			out.Code = "provider_unavailable"
			out.Retry = true
		case *code == 401 || *code == 403:
			out.Code = "invalid_credentials"
		}
	case "feishu":
		switch *code {
		case 9499, 99991400, 99991401:
			out.Code = "rate_limited"
			out.Retry = true
		case 99991663, 19021, 19024:
			out.Code = "invalid_credentials"
		case 99991500:
			out.Code = "provider_unavailable"
			out.Retry = true
		}
	case "dingtalk":
		switch *code {
		case 130101, 90018:
			out.Code = "rate_limited"
			out.Retry = true
		case 40014, 40035, 310000:
			out.Code = "invalid_credentials"
		case -1:
			out.Code = "provider_unavailable"
			out.Retry = true
		}
	case "wecom":
		switch *code {
		case 45009, 45011:
			out.Code = "rate_limited"
			out.Retry = true
		case 40014, 40058, 93000:
			out.Code = "invalid_credentials"
		case -1:
			out.Code = "provider_unavailable"
			out.Retry = true
		}
	}
	return out
}

func retryAfter(raw string, now time.Time) time.Duration {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		return time.Duration(min(n, int64(30*24*3600))) * time.Second
	}
	if at, err := http.ParseTime(raw); err == nil && at.After(now) {
		return min(at.Sub(now), 30*24*time.Hour)
	}
	return 0
}
