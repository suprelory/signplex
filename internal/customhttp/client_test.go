package customhttp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"signplex/internal/outbound"
)

func TestSubmissionUsesHTTP1AfterHTTP2Status(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			var submissions atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/status":
					if r.ProtoMajor != 2 {
						t.Errorf("status request used %s, want HTTP/2", r.Proto)
					}
				case "/submit":
					submissions.Add(1)
					if r.ProtoMajor != 1 || r.Method != method {
						t.Errorf("submission used %s %s, want %s HTTP/1.1", r.Method, r.Proto, method)
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				io.WriteString(w, `{"success":true}`)
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			transport := server.Client().Transport.(*http.Transport)
			defer transport.CloseIdleConnections()
			client := New(outbound.Route{Transport: transport}, func(context.Context) (string, error) { return "Test-UA", nil })
			status, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/status", nil)
			if err != nil {
				t.Fatal(err)
			}
			if response, failure := client.Send(status, false); failure != nil || response.HTTP != http.StatusOK {
				t.Fatalf("status request failed: response=%+v failure=%+v", response, failure)
			}
			submit, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/submit", nil)
			if err != nil {
				t.Fatal(err)
			}
			if response, failure := client.Send(submit, true); failure != nil || response.HTTP != http.StatusOK {
				t.Fatalf("submission failed: response=%+v failure=%+v", response, failure)
			}
			transport.CloseIdleConnections()
			if response, failure := client.Send(status.Clone(t.Context()), false); failure != nil || response.HTTP != http.StatusOK {
				t.Fatalf("status request after submission failed: response=%+v failure=%+v", response, failure)
			}
			if got := submissions.Load(); got != 1 {
				t.Fatalf("received %d submissions, want 1", got)
			}
		})
	}
}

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
