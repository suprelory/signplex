package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
)

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

func TestTransportFailurePreservesBusinessCodeAndClassifiesWrappedErrors(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.invalid/private?key=private", nil)
	if err != nil {
		t.Fatal(err)
	}
	ua := func(context.Context) (string, error) { return "test", nil }
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"dns_error", &net.DNSError{Name: "private"}},
		{"connect_error", &net.OpError{Op: "dial", Err: errors.New("private")}},
		{"tls_error", &tls.CertificateVerificationError{Err: errors.New("private")}},
		{"timeout", context.DeadlineExceeded},
		{"canceled", context.Canceled},
		{"network", errors.New("private")},
	} {
		t.Run(tc.want, func(t *testing.T) {
			wrapped := &url.Error{URL: "https://private", Op: "read", Err: tc.err}
			client := NewHTTPClient(failingTransport{fmt.Errorf("transport: %w", wrapped)})
			for _, proxied := range []bool{false, true} {
				_, failure := Send(client, ua, proxied, req)
				wantCode := "network"
				if proxied {
					wantCode = "proxy_unavailable"
				}
				if failure == nil || failure.Code != wantCode || !failure.Temporary() || failure.Network != (NetworkError{Cause: tc.want, Method: "POST"}) {
					t.Fatalf("incorrect transport diagnostic for %s, proxied=%t: %+v", tc.want, proxied, failure)
				}
			}
		})
	}
}
