// Package outbound builds transports for administrator-configured proxy nodes.
package outbound

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

var ErrAuth = errors.New("代理认证失败")

func Parse(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "#\\") || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("请输入完整的代理地址，地址中仅可包含协议、认证信息、主机和端口")
	}
	var port string
	switch u.Scheme {
	case "http":
		port = "80"
	case "https":
		port = "443"
	case "socks5", "socks5h":
		port = "1080"
		if u.User != nil {
			pass, _ := u.User.Password()
			if len(u.User.Username()) > 255 || len(pass) > 255 {
				return nil, errors.New("SOCKS5 用户名和密码各最多 255 字节")
			}
		}
	default:
		return nil, errors.New("代理协议应为 HTTP、HTTPS、SOCKS5 或 SOCKS5H")
	}
	host := u.Hostname()
	if strings.Contains(host, ":") && !strings.HasPrefix(u.Host, "[") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("代理主机或端口无效")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return nil, errors.New("代理端口应在 1 至 65535 之间")
		}
		port = strconv.FormatUint(n, 10)
	}
	u.Host, u.Path, u.RawPath = net.JoinHostPort(host, port), "", ""
	return u, nil
}

// A Route belongs to one operation. Key identifies the proxy and its revision.
type Route struct {
	Key       string
	Transport *http.Transport
	endpoint  *url.URL
	socks     proxy.ContextDialer
	lease     *routeLease
}

func NewRoute(key string, u *url.URL) (Route, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	r := Route{Key: key, Transport: t, endpoint: u}
	if u.Scheme == "http" || u.Scheme == "https" {
		t.Proxy = http.ProxyURL(u)
		t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, res *http.Response) error {
			if res.StatusCode == http.StatusProxyAuthRequired {
				return ErrAuth
			}
			return nil
		}
		return r, nil
	}
	var auth *proxy.Auth
	if u.User != nil {
		pass, _ := u.User.Password()
		auth = &proxy.Auth{User: u.User.Username(), Password: pass}
	}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: 10 * time.Second})
	if err != nil {
		return Route{}, err
	}
	r.socks = d.(proxy.ContextDialer)
	t.Proxy = nil
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if u.Scheme == "socks5" {
			return DialResolved(ctx, network, address, nil, r.socks.DialContext)
		}
		return r.socks.DialContext(ctx, network, address)
	}
	return r, nil
}

func (r Route) Close() {
	if r.lease != nil {
		r.lease.release()
	} else if r.Transport != nil {
		r.Transport.CloseIdleConnections()
	}
}

// DialResolved pins each attempt to an IP returned by the local resolver.
func DialResolved(ctx context.Context, network, address string, allowed func(net.IP) bool, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	err = errors.New("no eligible destination address")
	for _, ip := range ips {
		if allowed != nil && !allowed(ip.IP) {
			continue
		}
		var conn net.Conn
		conn, err = dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

// DialPinned tunnels to an already validated IP for external icon requests.
// CONNECT keeps the destination IP separate from the original HTTP Host and TLS name.
func (r Route) DialPinned(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if r.socks != nil {
		return r.socks.DialContext(ctx, network, address)
	}
	var d net.Dialer
	var conn net.Conn
	var err error
	if r.endpoint.Scheme == "https" {
		config := r.Transport.TLSClientConfig.Clone()
		if config == nil {
			config = &tls.Config{}
		}
		config.ServerName, config.NextProtos = r.endpoint.Hostname(), []string{"http/1.1"}
		conn, err = (&tls.Dialer{NetDialer: &d, Config: config}).DialContext(ctx, "tcp", r.endpoint.Host)
	} else {
		conn, err = d.DialContext(ctx, "tcp", r.endpoint.Host)
	}
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: make(http.Header)}
	if user := r.endpoint.User; user != nil {
		pass, _ := user.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+pass)))
	}
	// Transport dials may outlive a single request's context.
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(io.LimitReader(conn, 32<<10))
	if err = req.Write(conn); err == nil {
		var resp *http.Response
		resp, err = http.ReadResponse(reader, req)
		if err == nil && resp.StatusCode != http.StatusOK {
			err = errors.New("proxy declined the icon connection")
		}
	}
	if err != nil || !stop() {
		conn.Close()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	if n := reader.Buffered(); n > 0 {
		head, _ := reader.Peek(n)
		return &tunnelConn{conn, io.MultiReader(bytes.NewReader(head), conn)}, nil
	}
	return conn, nil
}

type tunnelConn struct {
	net.Conn
	reader io.Reader
}

func (c *tunnelConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
