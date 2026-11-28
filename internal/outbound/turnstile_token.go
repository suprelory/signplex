package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
)

type TurnstileToken struct {
	Value      string
	UserAgent  string
	JSONField  string // Empty means the New API query parameter "turnstile".
	QueryField string
	FormField  string
}

type turnstileRequest struct {
	method, target string
	token          TurnstileToken
	used           atomic.Bool
}
type turnstileContextKey struct{}

// A token is scoped to one exact endpoint and one send. It is never persisted.
func WithTurnstile(ctx context.Context, method, target string, token TurnstileToken) context.Context {
	return context.WithValue(ctx, turnstileContextKey{}, &turnstileRequest{method: method, target: target, token: token})
}

// Configurable text rewards must not persist a token echoed by the upstream.
func TurnstileSafeValue(ctx context.Context, value *string) *string {
	v, _ := ctx.Value(turnstileContextKey{}).(*turnstileRequest)
	if value != nil && v != nil && v.token.Value != "" && strings.Contains(*value, v.token.Value) {
		return nil
	}
	return value
}

func applyTurnstile(req *http.Request) (string, *Failure) {
	v, _ := req.Context().Value(turnstileContextKey{}).(*turnstileRequest)
	if v == nil || v.method != req.Method || v.target != req.URL.String() {
		return "", nil
	}
	if v.used.Swap(true) {
		return "", &Failure{Code: "turnstile_token_used"}
	}
	if v.token.FormField != "" {
		var raw []byte
		if req.Body != nil {
			var err error
			raw, err = io.ReadAll(io.LimitReader(req.Body, (2<<20)+1))
			req.Body.Close()
			if err != nil || len(raw) > 2<<20 {
				return "", &Failure{Code: "invalid_request"}
			}
		}
		form, err := url.ParseQuery(string(raw))
		if err != nil {
			return "", &Failure{Code: "invalid_request"}
		}
		form.Set(v.token.FormField, v.token.Value)
		raw = []byte(form.Encode())
		req.Body = io.NopCloser(bytes.NewReader(raw))
		req.ContentLength = int64(len(raw))
		req.GetBody = nil
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else if v.token.JSONField != "" {
		body := map[string]json.RawMessage{}
		if req.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(req.Body, (2<<20)+1))
			req.Body.Close()
			if err != nil || len(raw) > 2<<20 || len(raw) > 0 && (json.Unmarshal(raw, &body) != nil || body == nil) {
				return "", &Failure{Code: "invalid_request"}
			}
		}
		body[v.token.JSONField], _ = json.Marshal(v.token.Value)
		raw, _ := json.Marshal(body)
		req.Body = io.NopCloser(bytes.NewReader(raw))
		req.ContentLength = int64(len(raw))
		req.GetBody = nil
		req.Header.Set("Content-Type", "application/json")
	} else {
		field := v.token.QueryField
		if field == "" {
			field = "turnstile"
		}
		q := req.URL.Query()
		q.Set(field, v.token.Value)
		req.URL.RawQuery = q.Encode()
	}
	return v.token.UserAgent, nil
}
