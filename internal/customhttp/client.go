package customhttp

import (
	"context"
	"io"
	"net/http"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
)

type Client struct {
	route outbound.Route
	ua    func(context.Context) (string, error)
}

func New(route outbound.Route, ua func(context.Context) (string, error)) *Client {
	return &Client{route: route, ua: ua}
}

func (c *Client) Send(req *http.Request, submit bool) (checkinrule.Response, *outbound.Failure) {
	var transport http.RoundTripper
	if c.route.Transport != nil {
		transport = c.route.Transport
	}
	if submit {
		// Even a GET check-in is a write. A fresh HTTP/1 transport avoids Go's
		// transparent retries of replayable requests on reused connections/HTTP2.
		base := c.route.Transport
		if base == nil {
			base = http.DefaultTransport.(*http.Transport)
		}
		t := base.Clone()
		t.DisableKeepAlives = true
		t.Protocols = new(http.Protocols)
		t.Protocols.SetHTTP1(true)
		// Clone retains ALPN protocols added by HTTP/2 initialization. Keep TLS
		// negotiation consistent with the HTTP/1-only submission transport.
		if t.TLSClientConfig != nil {
			t.TLSClientConfig.NextProtos = []string{"http/1.1"}
		}
		transport = t
		defer t.CloseIdleConnections()
		req.GetBody = nil
	}
	resp, f := outbound.Send(outbound.NewHTTPClient(transport), c.ua, c.route.Key != "", req)
	if f != nil {
		return checkinrule.Response{HTTP: f.HTTP}, f
	}
	defer resp.Body.Close()
	r := checkinrule.Response{HTTP: resp.StatusCode}
	fail := func(code string) (checkinrule.Response, *outbound.Failure) {
		return r, &outbound.Failure{Code: code, HTTP: r.HTTP, RetryAfter: outbound.RetryAfter(resp.Header.Get("Retry-After"))}
	}
	switch {
	case r.HTTP/100 == 3:
		return fail("redirect")
	case r.HTTP == 429:
		return fail("rate_limit")
	case r.HTTP == 407 && c.route.Key != "":
		return fail("proxy_auth")
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return r, outbound.BodyReadFailure(req, resp, err)
	}
	if len(raw) > limit {
		return fail("response_too_large")
	}
	if outbound.TurnstilePage(raw) {
		return r, outbound.TurnstileFailure(resp, true)
	}
	r.Data, err = checkinrule.Decode(raw)
	if checkinrule.TurnstileError(r.Data) {
		return r, outbound.TurnstileFailure(resp, true)
	}
	switch {
	case r.HTTP == 401:
		return fail("auth_invalid")
	case r.HTTP == 403:
		return fail("forbidden")
	case r.HTTP >= 500:
		return fail("remote_unavailable")
	case r.HTTP/100 != 2:
		return fail("http_error")
	case err != nil:
		return fail("invalid_response")
	}
	return r, nil
}
