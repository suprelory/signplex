package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestTurnstileTokenScopeAndSingleUse(t *testing.T) {
	ctx := WithTurnstile(context.Background(), "POST", "https://site.example/prefix/sign?keep=yes", TurnstileToken{Value: "token+/=&", UserAgent: "solver-UA"})
	other, _ := http.NewRequestWithContext(ctx, "GET", "https://site.example/prefix/sign?keep=yes", nil)
	if ua, f := applyTurnstile(other); ua != "" || f != nil || other.URL.Query().Has("turnstile") {
		t.Fatal("token escaped scope")
	}
	r, _ := http.NewRequestWithContext(ctx, "POST", "https://site.example/prefix/sign?keep=yes", nil)
	ua, f := applyTurnstile(r)
	if f != nil || ua != "solver-UA" || r.URL.Query().Get("keep") != "yes" || r.URL.Query().Get("turnstile") != "token+/=&" {
		t.Fatal("incorrect token injection")
	}
	again, _ := http.NewRequestWithContext(ctx, "POST", "https://site.example/prefix/sign?keep=yes", nil)
	if _, f = applyTurnstile(again); f == nil || f.Code != "turnstile_token_used" {
		t.Fatal("token reused")
	}
}

func TestTurnstileJSONPreservesRequest(t *testing.T) {
	ctx := WithTurnstile(context.Background(), "POST", "https://site.example/sign", TurnstileToken{Value: "token", JSONField: "turnstile_token"})
	r, _ := http.NewRequestWithContext(ctx, "POST", "https://site.example/sign", bytes.NewBufferString(`{"other":"value"}`))
	if _, f := applyTurnstile(r); f != nil {
		t.Fatal(f)
	}
	var body map[string]string
	if json.NewDecoder(r.Body).Decode(&body) != nil || body["other"] != "value" || body["turnstile_token"] != "token" || r.Header.Get("Content-Type") != "application/json" {
		t.Fatal("incorrect JSON injection")
	}
}
