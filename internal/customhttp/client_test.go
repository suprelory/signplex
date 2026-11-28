package customhttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"signplex/internal/outbound"
)

func TestRedirectsNeverForwardCredentials(t *testing.T) {
	var external atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { external.Add(1) }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	c := New(outbound.Route{}, func(context.Context) (string, error) { return "Test-UA", nil })
	for _, method := range []string{"GET", "POST"} {
		r, err := http.NewRequestWithContext(t.Context(), method, server.URL+"?key=private", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Cookie", "sid=private")
		_, f := c.Send(r, true)
		if f == nil || f.Code != "redirect" || f.HTTP != 307 || external.Load() != 0 {
			t.Fatal("followed credential-bearing redirect", f)
		}
	}
}
