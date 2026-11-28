package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/service"
)

func TestProxyDiagnosticsThroughManagementAPI(t *testing.T) {
	runner := testRunner(t)
	ctx := t.Context()
	if _, err := runner.SetUserAgent(ctx, "Proxy-Test"); err != nil {
		t.Fatal(err)
	}
	const password = "fixture-proxy-password"
	var requests atomic.Int32
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("management or account credentials reached the probe")
		}
		if r.Header.Get("Proxy-Authorization") == "" {
			w.WriteHeader(407)
			return
		}
		if r.Method == http.MethodConnect {
			if r.Host != "www.cloudflare.com:443" && r.Host != "api.ip.sb:443" {
				t.Errorf("unexpected default target %s", r.Host)
			}
			w.WriteHeader(407)
			return
		}
		if r.UserAgent() != "Proxy-Test" || r.Method != "GET" || !r.URL.IsAbs() || r.URL.Host != "target.invalid" {
			t.Error("wrong test route or headers")
		}
		switch r.URL.Path {
		case "/ready":
			if r.URL.Query().Get("check") != "query-secret" {
				t.Error("custom target query was lost")
			}
			w.WriteHeader(204)
		case "/redirect":
			http.Redirect(w, r, "http://target.invalid/followed", 302)
		case "/denied":
			http.Error(w, "fixture-sensitive-body", 403)
		default:
			t.Errorf("unexpected target path %s", r.URL.Path)
		}
	}))
	defer node.Close()
	authURL := strings.Replace(node.URL, "://", "://user:"+password+"@", 1)
	saved, err := runner.SaveProxy(ctx, "", service.ProxyInput{Name: "one", URL: &authURL})
	if err != nil {
		t.Fatal(err)
	}
	h := New(runner, "")
	type data = map[string]any
	call := func(h http.Handler, path string, input data, code int, output any) {
		t.Helper()
		b, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://localhost/api/v1/proxies/"+path, bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:3200"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", "other=fixture-sensitive-cookie")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		for _, secret := range []string{password, "fixture-sensitive-body", "query-secret", "fixture-sensitive-cookie"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("sensitive diagnostic response")
			}
		}
		if w.Code != code {
			t.Fatalf("%s returned %d, want %d: %s", path, w.Code, code, w.Body.String())
		}
		if output != nil {
			if err := json.Unmarshal(w.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
	}
	valid := data{"proxy_url": authURL, "target_url": "http://target.invalid/ready?check=query-secret"}
	call(New(runner, "admin"), "test", valid, 401, nil)
	for _, input := range []data{{}, {"proxy_url": ""}, {"proxy_id": saved.ID}, {"proxy_id": saved.ID, "revision": 0}, {"proxy_url": authURL, "revision": 1},
		{"proxy_url": authURL, "proxy_id": saved.ID, "revision": 1}, {"proxy_url": "ftp://node.invalid"}} {
		call(h, "test", input, 400, nil)
	}
	for _, target := range []string{"ftp://server.invalid", "//server.invalid", "http://u:p@target.invalid", "http://target.invalid/#frag", "https://target.invalid:65536", "https://target.invalid:0"} {
		call(h, "test", data{"proxy_url": authURL, "target_url": target}, 400, nil)
	}
	call(h, "test", data{"proxy_id": "missing", "revision": 1}, 404, nil)
	call(h, "test", data{"proxy_id": saved.ID, "revision": 2}, 409, nil)
	if requests.Load() != 0 {
		t.Fatal("invalid request opened a proxy connection")
	}
	for _, tc := range []struct {
		input   data
		outcome string
		status  int
	}{
		{valid, "responded", 204},
		{data{"proxy_id": saved.ID, "revision": 1, "target_url": "http://target.invalid/denied"}, "responded", 403},
		{data{"proxy_url": authURL, "target_url": "http://target.invalid/redirect"}, "responded", 302},
		{data{"proxy_url": node.URL, "target_url": "http://target.invalid/ready"}, "proxy_auth", 407},
		{data{"proxy_id": saved.ID, "revision": 1}, "proxy_auth", 407},
	} {
		var v service.ProxyTestResult
		call(h, "test", tc.input, 200, &v)
		if v.Outcome != tc.outcome || v.HTTP != tc.status || v.DurationMS < 0 {
			t.Fatalf("test feedback %+v", v)
		}
	}
	if requests.Load() != 5 {
		t.Fatal("more than one request per connectivity test")
	}
	proxies, err := service.Proxies(ctx, runner.DB)
	if err != nil || len(proxies) != 1 || proxies[0] != saved {
		t.Fatal("draft or custom target wrote to saved configuration", err)
	}

	path := saved.ID + "/location/refresh"
	call(h, path, data{}, 400, nil)
	call(h, path, data{"revision": 99}, 409, nil)
	var loc service.ProxyLocation
	call(h, path, data{"revision": 1}, 200, &loc)
	if loc.ErrorCode != "proxy_auth" || loc.ObservedAt != 0 || requests.Load() != 6 {
		t.Fatalf("unexpected location feedback %+v", loc)
	}
	call(h, path, data{"revision": 1}, 200, &loc)
	if requests.Load() != 6 {
		t.Fatal("automatic refresh ignored cached failure")
	}
	call(h, path, data{"revision": 1, "force": true}, 200, &loc)
	if requests.Load() != 7 {
		t.Fatal("manual refresh did not retry")
	}
}

func TestProxyTestReportsTLSFailure(t *testing.T) {
	node := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "untrusted TLS") }))
	defer node.Close()
	runner := testRunner(t)
	v, err := runner.TestProxy(t.Context(), service.ProxyTestInput{ProxyURL: &node.URL, TargetURL: "http://target.invalid/"})
	if err != nil || v.Outcome != "tls_error" || v.HTTP != 0 {
		t.Fatalf("TLS feedback %+v %v", v, err)
	}
}

func TestProxyTestReportsTimeout(t *testing.T) {
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer node.Close()
	runner := testRunner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	v, err := runner.TestProxy(ctx, service.ProxyTestInput{ProxyURL: &node.URL, TargetURL: "http://target.invalid/slow"})
	if err != nil || v.Outcome != "timeout" || v.HTTP != 0 || v.DurationMS <= 0 {
		t.Fatalf("timeout feedback %+v %v", v, err)
	}
}
