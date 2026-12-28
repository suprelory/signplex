package outbound

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestParseProxy(t *testing.T) {
	for raw, want := range map[string]string{
		"http://localhost": "localhost:80", "HTTPS://user:p%40ss@localhost": "localhost:443",
		"socks5h://[::1]": "[::1]:1080", "socks5://localhost:0090/": "localhost:90",
	} {
		u, err := Parse(raw)
		if err != nil || u.Host != want {
			t.Fatalf("expected proxy host %s, got %v", want, err)
		}
	}
	for _, raw := range []string{"", "ftp://host", "http://", "http://host:0", "https://host:65536", "http://host:", "http://host/path", "http://host?a", "http://host#x", "socks5://::1"} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func reusedProxyRoute(t *testing.T, u *url.URL) Route {
	t.Helper()
	var pool RoutePool
	t.Cleanup(pool.Close)
	resolve := func() (int, *url.URL, error) { return 1, u, nil }
	r, err := pool.Acquire("test", resolve)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	next, err := pool.Acquire("test", resolve)
	if err != nil || r.Transport != next.Transport {
		t.Fatal("same revision failed to reuse transport", err)
	}
	return next
}

func TestForwardAndConnectProxies(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials reached origin")
		}
		if r.UserAgent() != "Diagnostic-Test" {
			t.Error("diagnostic User-Agent missing from origin request")
		}
		fmt.Fprint(w, "origin")
	}))
	defer origin.Close()
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("test:p@ss")) {
					w.WriteHeader(http.StatusProxyAuthRequired)
					return
				}
				if r.Method != http.MethodConnect {
					if !r.URL.IsAbs() || r.URL.Host != "site.invalid" {
						t.Errorf("incorrect forwarding target %s", r.URL)
					}
					fmt.Fprint(w, "proxy")
					return
				}
				if r.Host != origin.Listener.Addr().String() {
					http.Error(w, "wrong destination", http.StatusBadRequest)
					return
				}
				dst, err := net.Dial("tcp", origin.Listener.Addr().String())
				if err != nil {
					t.Error(err)
					return
				}
				defer dst.Close()
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
				rw.Flush()
				go func() { io.Copy(dst, rw.Reader); dst.Close() }()
				io.Copy(conn, dst)
			})
			var srv *httptest.Server
			if scheme == "https" {
				srv = httptest.NewTLSServer(handler)
			} else {
				srv = httptest.NewServer(handler)
			}
			defer srv.Close()
			u, err := Parse(scheme + "://test:p%40ss@" + srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			route := reusedProxyRoute(t, u)
			defer route.Close()
			roots := x509.NewCertPool()
			roots.AddCert(origin.Certificate())
			if scheme == "https" {
				roots.AddCert(srv.Certificate())
			}
			route.Transport.TLSClientConfig.RootCAs = roots
			get := func(tr *http.Transport, url, want string) {
				t.Helper()
				h := http.Client{Transport: tr, Timeout: 3 * time.Second}
				resp, failure := ProbeGET(t.Context(), &h, url, "Diagnostic-Test")
				if failure != nil {
					t.Fatal(failure)
				}
				defer resp.Body.Close()
				got, err := io.ReadAll(resp.Body)
				if err != nil || string(got) != want {
					t.Fatalf("response %q, error %v", got, err)
				}
			}
			get(route.Transport, "http://site.invalid/account", "proxy")
			get(route.Transport, origin.URL, "origin")
			pinned := route.Transport.Clone()
			pinned.Proxy, pinned.DialContext = nil, route.DialPinned
			defer pinned.CloseIdleConnections()
			get(pinned, origin.URL, "origin")
		})
	}
}

func TestSOCKSDNSAndAuthentication(t *testing.T) {
	for _, scheme := range []string{"socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			host := "localhost"
			if scheme == "socks5h" {
				host = "proxy-resolves.invalid"
			}
			finished := make(chan error, 1)
			go func() { finished <- serveSOCKSRequest(ln, host) }()
			u, err := Parse(scheme + "://test:pw@" + ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			route := reusedProxyRoute(t, u)
			defer route.Close()
			client := http.Client{Transport: route.Transport, Timeout: 4 * time.Second}
			resp, failure := ProbeGET(t.Context(), &client, "http://"+host+"/api/status", "Diagnostic-Test")
			if failure != nil {
				t.Fatal(failure)
			}
			resp.Body.Close()
			if err := <-finished; err != nil || resp.StatusCode != 204 {
				t.Fatalf("SOCKS request: %d %v", resp.StatusCode, err)
			}
		})
	}
}

// The fixture accepts one authenticated CONNECT and answers the HTTP request itself.
func serveSOCKSRequest(ln net.Listener, host string) error {
	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	r := bufio.NewReader(conn)
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(r, b)
		return b, err
	}
	field := func() (string, error) {
		n, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		b, err := read(int(n))
		return string(b), err
	}
	version, err := r.ReadByte()
	methods, e := field()
	if err != nil || e != nil || version != 5 || !strings.ContainsRune(methods, 2) {
		return fmt.Errorf("missing SOCKS5 username/password method")
	}
	conn.Write([]byte{5, 2})
	version, err = r.ReadByte()
	user, e := field()
	pass, e2 := field()
	if err != nil || e != nil || e2 != nil || version != 1 || user != "test" || pass != "pw" {
		return fmt.Errorf("incorrect SOCKS credentials")
	}
	conn.Write([]byte{1, 0})
	cmd, err := read(4)
	if err != nil || cmd[0] != 5 || cmd[1] != 1 {
		return fmt.Errorf("expected SOCKS CONNECT")
	}
	if host == "localhost" {
		size := map[byte]int{1: 4, 4: 16}[cmd[3]]
		ip, err := read(size)
		if err != nil || !net.IP(ip).IsLoopback() {
			return fmt.Errorf("SOCKS5 did not send a resolved loopback IP")
		}
	} else {
		name, err := field()
		if err != nil || cmd[3] != 3 || name != host {
			return fmt.Errorf("SOCKS5H did not send the hostname")
		}
	}
	port, err := read(2)
	if err != nil || port[0] != 0 || port[1] != 80 {
		return fmt.Errorf("incorrect target port")
	}
	conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
	req, err := http.ReadRequest(r)
	if err != nil || req.Host != host || req.URL.Path != "/api/status" || req.UserAgent() != "Diagnostic-Test" {
		return fmt.Errorf("incorrect HTTP request inside SOCKS tunnel")
	}
	_, err = io.WriteString(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
	return err
}

func TestPinnedDialRejectsPrivateIconBeforeProxy(t *testing.T) {
	_, err := DialResolved(t.Context(), "tcp", "127.0.0.1:80", func(ip net.IP) bool { return !ip.IsLoopback() },
		func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("forbidden address reached the proxy")
			return nil, nil
		})
	if err == nil {
		t.Fatal("private endpoint accepted")
	}
}
